// SPDX-License-Identifier: GPL-2.0-or-later
// Pure, testable helper utilities shared by Wayland and Portal backends.
#pragma once

#include <algorithm>
#include <atomic>
#include <cerrno>
#include <cstddef>
#include <cstdint>
#include <cstring>
#include <fcntl.h>
#include <limits>
#include <map>
#include <poll.h>
#include <set>
#include <string>
#include <sys/stat.h>
#include <unistd.h>
#include <utility>
#include <vector>

inline constexpr uint32_t kSvncMaxDimension = 16384;
inline constexpr size_t kSvncMaxPixels = 64 * 1024 * 1024;
// Mutter requires up to 384x384 cursor metadata buffers on HiDPI displays.
inline constexpr uint32_t kSvncMaxCursorDimension = 384;
inline constexpr uint32_t kSvncSpaChunkFlagCorrupted = 1u;

// Matches wl_output_transform enum values 0..7.
inline constexpr uint32_t kSvncTransformNormal = 0;
inline constexpr uint32_t kSvncTransform90 = 1;
inline constexpr uint32_t kSvncTransform180 = 2;
inline constexpr uint32_t kSvncTransform270 = 3;
inline constexpr uint32_t kSvncTransformFlipped = 4;
inline constexpr uint32_t kSvncTransformFlipped90 = 5;
inline constexpr uint32_t kSvncTransformFlipped180 = 6;
inline constexpr uint32_t kSvncTransformFlipped270 = 7;

inline bool svncTransformSwapsAxes(uint32_t transform) {
    return transform == kSvncTransform90 || transform == kSvncTransform270 ||
           transform == kSvncTransformFlipped90 || transform == kSvncTransformFlipped270;
}

inline void svncTransformedDimensions(uint32_t bufW, uint32_t bufH, uint32_t transform, int &outW, int &outH) {
    if (svncTransformSwapsAxes(transform)) {
        outW = static_cast<int>(bufH);
        outH = static_cast<int>(bufW);
    } else {
        outW = static_cast<int>(bufW);
        outH = static_cast<int>(bufH);
    }
}

inline void svncCopyRowToBGRX(char *dst, const uint8_t *src, int pixelCount, bool swapRB) {
    if (pixelCount <= 0) return;
    if (!swapRB) {
        memcpy(dst, src, static_cast<size_t>(pixelCount) * 4);
        return;
    }
    for (int i = 0; i < pixelCount; ++i) {
        dst[i * 4 + 0] = static_cast<char>(src[i * 4 + 2]);
        dst[i * 4 + 1] = static_cast<char>(src[i * 4 + 1]);
        dst[i * 4 + 2] = static_cast<char>(src[i * 4 + 0]);
        dst[i * 4 + 3] = 0;
    }
}

// Converts a transformed buffer (where the compositor applied wl_output_transform)
// into upright BGRX pixels of size outW x outH.
inline void svncUntransformToBGRX(char *dst, int outW, int outH,
                                  const uint8_t *src, uint32_t bufW, uint32_t bufH,
                                  uint32_t srcStride, uint32_t transform, bool swapRB) {
    if (!dst || !src || outW <= 0 || outH <= 0 || !bufW || !bufH) return;
    int expectedW = 0, expectedH = 0;
    svncTransformedDimensions(bufW, bufH, transform, expectedW, expectedH);
    if (outW != expectedW || outH != expectedH) return;
    if (transform == kSvncTransformNormal) {
        for (int y = 0; y < outH; ++y) {
            svncCopyRowToBGRX(dst + static_cast<size_t>(y) * outW * 4,
                              src + static_cast<size_t>(y) * srcStride, outW, swapRB);
        }
        return;
    }
    const int bw = static_cast<int>(bufW);
    const int bh = static_cast<int>(bufH);
    for (int y = 0; y < outH; ++y) {
        for (int x = 0; x < outW; ++x) {
            int sx = x, sy = y;
            switch (transform) {
            case kSvncTransform90:
                // Buffer rotated 90 deg CCW -> upright (x,y) comes from (y, bh - 1 - x)
                sx = y;
                sy = bh - 1 - x;
                break;
            case kSvncTransform180:
                sx = bw - 1 - x;
                sy = bh - 1 - y;
                break;
            case kSvncTransform270:
                sx = bw - 1 - y;
                sy = x;
                break;
            case kSvncTransformFlipped:
                sx = bw - 1 - x;
                sy = y;
                break;
            case kSvncTransformFlipped90:
                // Flip horizontally, then rotate 90 deg CCW -> (x,y) comes from (y, x)
                sx = y;
                sy = x;
                break;
            case kSvncTransformFlipped180:
                sx = x;
                sy = bh - 1 - y;
                break;
            case kSvncTransformFlipped270:
                // Flip horizontally, then rotate 270 deg CCW -> (x,y) comes from (bw - 1 - y, bh - 1 - x)
                sx = bw - 1 - y;
                sy = bh - 1 - x;
                break;
            default:
                sx = std::clamp(x, 0, bw - 1);
                sy = std::clamp(y, 0, bh - 1);
                break;
            }
            const uint8_t *sp = src + static_cast<size_t>(sy) * srcStride + static_cast<size_t>(sx) * 4;
            char *dp = dst + (static_cast<size_t>(y) * outW + x) * 4;
            if (!swapRB) {
                dp[0] = static_cast<char>(sp[0]);
                dp[1] = static_cast<char>(sp[1]);
                dp[2] = static_cast<char>(sp[2]);
                dp[3] = 0;
            } else {
                dp[0] = static_cast<char>(sp[2]);
                dp[1] = static_cast<char>(sp[1]);
                dp[2] = static_cast<char>(sp[0]);
                dp[3] = 0;
            }
        }
    }
}

inline std::string svncSanitizeDBusSender(const char *uniqueName) {
    std::string out;
    if (!uniqueName) return out;
    if (*uniqueName == ':') ++uniqueName;
    for (; *uniqueName; ++uniqueName) {
        out += (*uniqueName == '.') ? '_' : *uniqueName;
    }
    return out;
}

struct SvncWaylandKeyOwners {
    using HeldKeys = std::map<uint32_t, uint32_t>; // Per viewer: keysym to physical keycode.
    std::map<uint32_t, unsigned> counts;

    // XKB counts every modifier press, so emit only the first one across all viewers.
    // Ordinary keys may repeat, including under a different Shift level.
    bool press(HeldKeys &keys, uint32_t sym, uint32_t code, bool modifier) {
        for (const auto &entry : keys) {
            if (entry.second == code) return !modifier;
        }
        keys.emplace(sym, code);
        return ++counts[code] == 1 || !modifier;
    }

    bool release(HeldKeys &keys, HeldKeys::iterator held) {
        auto owner = counts.find(held->second);
        keys.erase(held);
        if (owner == counts.end() || --owner->second) return false;
        counts.erase(owner);
        return true;
    }
};

inline void svncMapLogicalPointer(int x, int y, int fbW, int fbH, int32_t logicalW, int32_t logicalH,
                                  double &outX, double &outY) {
    if (fbW <= 0 || fbH <= 0) {
        outX = 0.0;
        outY = 0.0;
        return;
    }
    const double targetW = logicalW > 0 ? static_cast<double>(logicalW) : static_cast<double>(fbW);
    const double targetH = logicalH > 0 ? static_cast<double>(logicalH) : static_cast<double>(fbH);
    outX = static_cast<double>(std::clamp(x, 0, fbW - 1)) * targetW / static_cast<double>(fbW);
    outY = static_cast<double>(std::clamp(y, 0, fbH - 1)) * targetH / static_cast<double>(fbH);
}

inline bool svncValidateCursorMetaBounds(size_t metaSize, size_t cursorStructSize, size_t bitmapStructSize,
                                         uint32_t bitmapOffset, uint32_t width, uint32_t height,
                                         int32_t stride, uint32_t pixelOffset) {
    if (metaSize < cursorStructSize) return false;
    if (bitmapOffset < cursorStructSize || bitmapOffset > metaSize) return false;
    if (metaSize - bitmapOffset < bitmapStructSize) return false;
    if (width == 0 || height == 0 || width > kSvncMaxCursorDimension || height > kSvncMaxCursorDimension) return false;
    if (stride < static_cast<int32_t>(width * 4)) return false;
    const size_t availFromBitmap = metaSize - bitmapOffset;
    if (pixelOffset > availFromBitmap) return false;
    const size_t neededPixels = static_cast<size_t>(stride) * static_cast<size_t>(height);
    if (neededPixels > availFromBitmap - pixelOffset) return false;
    return true;
}

// A cursor-only update can follow the last desktop image. Drain a finite batch
// before returning any buffers, then stage its pixel and cursor changes in order.
template <typename Dequeue, typename Consume>
inline void svncProcessPipeWireBatch(Dequeue dequeue, Consume consume) {
    auto *first = dequeue();
    if (!first) return;
    std::vector<decltype(first)> rest;
    while (auto *buffer = dequeue()) rest.push_back(buffer);
    consume(first);
    for (auto *buffer : rest) consume(buffer);
}

// Only a new pixel buffer can repair skipped changes, even if an older staged frame is displayed.
inline bool svncTakePipeWireRefresh(bool &pending, bool skippedPixels, bool hasPixels) {
    if (skippedPixels) pending = true;
    return hasPixels && std::exchange(pending, false);
}

struct SvncPipeWireFrameBounds {
    uint32_t bufW = 0;
    uint32_t bufH = 0;
    int cropX = 0;
    int cropY = 0;
    int cropW = 0;
    int cropH = 0;
    int32_t stride = 0;
    uint32_t chunkOffset = 0;
    uint32_t chunkSize = 0;
    uint32_t chunkFlags = 0;
    uint32_t maxSize = 0;
};

// Validates that every pixel read from a cropped PipeWire frame falls within both
// the valid chunk range [0, chunkSize) and the underlying buffer [0, maxSize).
// Row-end padding between rows is allowed; trailing padding after the last cropped row is optional.
inline bool svncValidatePipeWireFrameBounds(const SvncPipeWireFrameBounds &b, size_t *requiredBytesOut = nullptr) {
    if (b.chunkFlags & kSvncSpaChunkFlagCorrupted) return false;
    if (!b.bufW || !b.bufH || b.bufW > kSvncMaxDimension || b.bufH > kSvncMaxDimension) return false;
    if (b.cropX < 0 || b.cropY < 0 || b.cropW <= 0 || b.cropH <= 0) return false;
    if (static_cast<uint64_t>(b.cropX) + static_cast<uint64_t>(b.cropW) > b.bufW) return false;
    if (static_cast<uint64_t>(b.cropY) + static_cast<uint64_t>(b.cropH) > b.bufH) return false;
    const uint64_t minStride = static_cast<uint64_t>(b.bufW) * 4u;
    if (b.stride <= 0 || static_cast<uint64_t>(b.stride) < minStride) return false;
    if (b.chunkSize == 0) return false;
    if (b.chunkOffset > b.maxSize) return false;
    const uint64_t availInBuffer = static_cast<uint64_t>(b.maxSize) - static_cast<uint64_t>(b.chunkOffset);
    const uint64_t lastRowIndex = static_cast<uint64_t>(b.cropY) + static_cast<uint64_t>(b.cropH - 1);
    const uint64_t stride64 = static_cast<uint64_t>(b.stride);
    if (lastRowIndex > std::numeric_limits<uint64_t>::max() / stride64) return false;
    const uint64_t lastRowOffset = lastRowIndex * stride64;
    const uint64_t rowEndBytes = (static_cast<uint64_t>(b.cropX) + static_cast<uint64_t>(b.cropW)) * 4u;
    if (rowEndBytes > stride64) return false;
    if (rowEndBytes > std::numeric_limits<uint64_t>::max() - lastRowOffset) return false;
    const uint64_t requiredBytes = lastRowOffset + rowEndBytes;
    if (requiredBytes > static_cast<uint64_t>(b.chunkSize)) return false;
    if (requiredBytes > availInBuffer) return false;
    if (requiredBytes > static_cast<uint64_t>(std::numeric_limits<size_t>::max())) return false;
    if (requiredBytesOut) *requiredBytesOut = static_cast<size_t>(requiredBytes);
    return true;
}

// Computes a page-aligned mmap window covering [mapOffset, mapOffset + maxSize).
inline bool svncComputeMemFdMapWindow(uint32_t mapOffset, uint32_t maxSize, size_t pageSize,
                                      off_t &alignedOffsetOut, size_t &deltaOut, size_t &mapLengthOut) {
    if (maxSize == 0 || pageSize == 0) return false;
    const uint64_t offset64 = static_cast<uint64_t>(mapOffset);
    const uint64_t page64 = static_cast<uint64_t>(pageSize);
    const uint64_t aligned = (offset64 / page64) * page64;
    const uint64_t delta = offset64 - aligned;
    const uint64_t mapLen = delta + static_cast<uint64_t>(maxSize);
    if (mapLen < delta || mapLen > static_cast<uint64_t>(std::numeric_limits<size_t>::max())) return false;
    if (aligned > static_cast<uint64_t>(std::numeric_limits<off_t>::max())) return false;
    alignedOffsetOut = static_cast<off_t>(aligned);
    deltaOut = static_cast<size_t>(delta);
    mapLengthOut = static_cast<size_t>(mapLen);
    return true;
}

// Tracks pending local-to-RFB clipboard text with generation guards so cleared/replaced
// selections and late async reads can never send stale clipboard text to clients.
struct SvncPendingClipboard {
    std::string text;
    bool dirty = false;
    bool invalidated = false;
    uint64_t generation = 0;

    uint64_t invalidate() {
        text.clear();
        dirty = false;
        invalidated = true;
        return ++generation;
    }

    uint64_t beginRead() {
        return invalidate();
    }

    bool completeRead(uint64_t readGeneration, std::string received) {
        if (readGeneration != generation) return false;
        text = std::move(received);
        dirty = true;
        return true;
    }
};

// After a constraint change the RFB framebuffer remains unavailable until
// a matching frame has been copied.
struct SvncWaylandFrameState {
    uint32_t width = 0, height = 0, format = 0;
    bool published = false;

    bool configured() const { return width != 0; }

    bool updateConstraints(uint32_t w, uint32_t h, uint32_t fmt, bool supported) {
        if (!supported || !w || !h || w > kSvncMaxDimension || h > kSvncMaxDimension ||
            static_cast<size_t>(w) * h > kSvncMaxPixels) {
            *this = {};
            return true;
        }
        if (width == w && height == h && format == fmt) return false;
        *this = {w, h, fmt, false};
        return true;
    }
};

struct SvncWaylandOutputIdentity {
    std::string name;        // wl_output.name (v4), e.g. "DP-1"
    std::string description; // wl_output.description (v4)
    std::string make;        // wl_output.geometry make
    std::string model;       // wl_output.geometry model

    bool hasReliableIdentity() const {
        // Only wl_output.name distinguishes connectors with identical monitors.
        // Make/model can look unique after both displays have been unplugged.
        return !name.empty();
    }
};

inline bool svncWaylandOutputMatches(const SvncWaylandOutputIdentity &saved,
                                     const SvncWaylandOutputIdentity &candidate) {
    if (!saved.hasReliableIdentity() || !candidate.hasReliableIdentity()) return false;
    return saved.name == candidate.name &&
           (saved.make.empty() || saved.make == candidate.make) &&
           (saved.model.empty() || saved.model == candidate.model) &&
           (saved.description.empty() || saved.description == candidate.description);
}

enum class SvncWaylandBackendMode {
    Auto,
    Direct,
    Portal,
};

inline SvncWaylandBackendMode svncParseWaylandBackendMode(const char *overrideMode, bool *unknownOut = nullptr) {
    if (unknownOut) *unknownOut = false;
    if (!overrideMode || !*overrideMode || !strcmp(overrideMode, "auto")) {
        return SvncWaylandBackendMode::Auto;
    }
    if (!strcmp(overrideMode, "portal")) {
        return SvncWaylandBackendMode::Portal;
    }
    if (!strcmp(overrideMode, "wlr") || !strcmp(overrideMode, "direct")) {
        return SvncWaylandBackendMode::Direct;
    }
    if (unknownOut) *unknownOut = true;
    return SvncWaylandBackendMode::Auto;
}

enum class SvncSelectedWaylandBackend {
    None,
    Direct,
    Portal,
};

struct SvncWaylandInitAttempt {
    bool ok = false;
    std::string error;
};

template <typename SupportsDirectFn, typename TryDirectFn, typename TryPortalFn>
inline SvncSelectedWaylandBackend svncSelectAndInitWaylandBackend(
    SvncWaylandBackendMode mode,
    bool haveDirect,
    bool havePortal,
    SupportsDirectFn &&supportsDirect,
    TryDirectFn &&tryDirect,
    TryPortalFn &&tryPortal,
    std::string &errorOut) {
    errorOut.clear();
    if (mode == SvncWaylandBackendMode::Direct) {
        if (!haveDirect) {
            errorOut = "SVNC_WAYLAND_BACKEND=direct requested, but this build was compiled without native Wayland support.";
            return SvncSelectedWaylandBackend::None;
        }
        SvncWaylandInitAttempt res = tryDirect();
        if (res.ok) return SvncSelectedWaylandBackend::Direct;
        errorOut = res.error;
        return SvncSelectedWaylandBackend::None;
    }
    if (mode == SvncWaylandBackendMode::Portal) {
        if (!havePortal) {
            errorOut = "SVNC_WAYLAND_BACKEND=portal requested, but this build was compiled without Portal/PipeWire support.";
            return SvncSelectedWaylandBackend::None;
        }
        SvncWaylandInitAttempt res = tryPortal();
        if (res.ok) return SvncSelectedWaylandBackend::Portal;
        errorOut = res.error;
        return SvncSelectedWaylandBackend::None;
    }
    if (haveDirect && supportsDirect()) {
        SvncWaylandInitAttempt directRes = tryDirect();
        if (directRes.ok) return SvncSelectedWaylandBackend::Direct;
        if (!havePortal) {
            errorOut = directRes.error;
            return SvncSelectedWaylandBackend::None;
        }
        SvncWaylandInitAttempt portalRes = tryPortal();
        if (portalRes.ok) return SvncSelectedWaylandBackend::Portal;
        errorOut = portalRes.error.empty() ? directRes.error : portalRes.error;
        return SvncSelectedWaylandBackend::None;
    }
    if (havePortal) {
        SvncWaylandInitAttempt portalRes = tryPortal();
        if (portalRes.ok) return SvncSelectedWaylandBackend::Portal;
        errorOut = portalRes.error;
        return SvncSelectedWaylandBackend::None;
    }
    if (haveDirect) {
        SvncWaylandInitAttempt directRes = tryDirect();
        if (directRes.ok) return SvncSelectedWaylandBackend::Direct;
        errorOut = directRes.error;
        return SvncSelectedWaylandBackend::None;
    }
    errorOut = "This build does not include Wayland support.";
    return SvncSelectedWaylandBackend::None;
}

enum class SvncPortalState {
    Idle,
    CreatingSession,
    SelectingDevices,
    SelectingSources,
    RequestingClipboard,
    Starting,
    OpeningPipeWire,
    Streaming,
    SuspendedForLock,
    StoppedByUser,
    Denied,
    Failed,
};

inline bool svncPortalIsPending(SvncPortalState s) {
    return s == SvncPortalState::CreatingSession ||
           s == SvncPortalState::SelectingDevices ||
           s == SvncPortalState::SelectingSources ||
           s == SvncPortalState::RequestingClipboard ||
           s == SvncPortalState::Starting ||
           s == SvncPortalState::OpeningPipeWire;
}

struct SvncPortalLifecycle {
    SvncPortalState state = SvncPortalState::Idle;
    bool screenLocked = false;
    bool closeWaitingClients = false;

    void onSessionClosed() {
        if (!screenLocked && svncPortalIsPending(state)) {
            onAuthorizationDenied();
            return;
        }
        // A later lock signal cannot distinguish a lock from an explicit stop.
        state = screenLocked ? SvncPortalState::SuspendedForLock : SvncPortalState::StoppedByUser;
    }

    void onAuthorizationDenied() {
        state = SvncPortalState::Denied;
        // Include viewers that just finished authentication in the previous RFB poll.
        closeWaitingClients = true;
    }

    void onTechnicalFailure(bool lockedNow, bool hasClients) {
        if (lockedNow) {
            screenLocked = true;
            state = SvncPortalState::SuspendedForLock;
            return;
        }
        state = SvncPortalState::Failed;
        if (hasClients) closeWaitingClients = true;
    }

    bool onPipeWireError(bool hasClients) {
        if (state != SvncPortalState::Streaming) return false;
        onTechnicalFailure(screenLocked, hasClients);
        return true;
    }

    bool onScreenLockChanged(bool locked, bool hasRestoreToken) {
        screenLocked = locked;
        if (locked) return false;
        if (state == SvncPortalState::SuspendedForLock && hasRestoreToken) {
            state = SvncPortalState::Idle;
            return true;
        }
        return false;
    }

    bool onNewAuthenticatedClient(bool lockedNow) {
        screenLocked = lockedNow;
        if (lockedNow) return false;
        if (state == SvncPortalState::SuspendedForLock) {
            state = SvncPortalState::Idle;
            return true;
        }
        return state == SvncPortalState::StoppedByUser ||
               state == SvncPortalState::Denied ||
               state == SvncPortalState::Failed ||
               state == SvncPortalState::Idle;
    }

    bool takeCloseWaitingClients() {
        bool v = closeWaitingClients;
        closeWaitingClients = false;
        return v;
    }
};

inline std::string svncReadRestoreToken(const std::string &path) {
    if (path.empty()) return {};
    int fd = open(path.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
    if (fd < 0) return {};
    struct stat st{};
    if (fstat(fd, &st) != 0 || !S_ISREG(st.st_mode) || (st.st_mode & 0077) != 0 ||
        st.st_size <= 0 || st.st_size > 4096) {
        close(fd);
        return {};
    }
    std::string token(static_cast<size_t>(st.st_size), '\0');
    size_t total = 0;
    while (total < token.size()) {
        ssize_t n = read(fd, token.data() + total, token.size() - total);
        if (n > 0) {
            total += static_cast<size_t>(n);
        } else if (n < 0 && errno == EINTR) {
            continue;
        } else {
            break;
        }
    }
    close(fd);
    if (total != token.size()) return {};
    while (!token.empty() && (token.back() == '\n' || token.back() == '\r')) token.pop_back();
    if (token.empty()) return {};
    for (unsigned char c : token) {
        if (c < 32 || c > 126) return {};
    }
    return token;
}

inline bool svncWriteRestoreToken(const std::string &path, const std::string &token) {
    if (path.empty() || token.empty() || token.size() > 4096) return false;
    for (unsigned char c : token) {
        if (c < 32 || c > 126) return false;
    }
    static std::atomic<uint64_t> seq{0};
    std::string tmp = path + ".tmp." + std::to_string(getpid()) + "." + std::to_string(++seq);
    int fd = open(tmp.c_str(), O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC | O_NOFOLLOW, 0600);
    if (fd < 0) return false;
    bool ok = (fchmod(fd, 0600) == 0);
    std::string payload = token + "\n";
    size_t writtenTotal = 0;
    while (ok && writtenTotal < payload.size()) {
        ssize_t n = write(fd, payload.data() + writtenTotal, payload.size() - writtenTotal);
        if (n > 0) {
            writtenTotal += static_cast<size_t>(n);
        } else if (n < 0 && errno == EINTR) {
            continue;
        } else {
            ok = false;
        }
    }
    ok = ok && (fsync(fd) == 0);
    close(fd);
    if (!ok || rename(tmp.c_str(), path.c_str()) != 0) {
        unlink(tmp.c_str());
        return false;
    }
    return true;
}

inline void svncRemoveRestoreToken(const std::string &path) {
    if (!path.empty()) unlink(path.c_str());
}

inline bool svncWriteAllNonBlocking(int fd, const std::string &data, uint64_t nowMsFn(), uint64_t timeoutMs = 200) {
    const char *ptr = data.data();
    size_t remaining = data.size();
    const uint64_t deadline = nowMsFn() + timeoutMs;
    int flags = fcntl(fd, F_GETFL, 0);
    if (flags >= 0) fcntl(fd, F_SETFL, flags | O_NONBLOCK);
    while (remaining > 0) {
        ssize_t written = write(fd, ptr, remaining);
        if (written > 0) {
            ptr += written;
            remaining -= static_cast<size_t>(written);
        } else if (written < 0 && errno == EINTR) {
            continue;
        } else if (written < 0 && (errno == EAGAIN || errno == EWOULDBLOCK)) {
            uint64_t now = nowMsFn();
            if (now >= deadline) return false;
            struct pollfd pfd{fd, POLLOUT, 0};
            if (poll(&pfd, 1, static_cast<int>(deadline - now)) <= 0) return false;
        } else {
            return false;
        }
    }
    return true;
}
