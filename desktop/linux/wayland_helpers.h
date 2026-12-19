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
#include <poll.h>
#include <string>
#include <sys/stat.h>
#include <unistd.h>
#include <vector>

inline constexpr uint32_t kSvncMaxDimension = 16384;
inline constexpr size_t kSvncMaxPixels = 64 * 1024 * 1024;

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
    if (width == 0 || height == 0 || width > 256 || height > 256) return false;
    if (stride < static_cast<int32_t>(width * 4)) return false;
    const size_t availFromBitmap = metaSize - bitmapOffset;
    if (pixelOffset > availFromBitmap) return false;
    const size_t neededPixels = static_cast<size_t>(stride) * static_cast<size_t>(height);
    if (neededPixels > availFromBitmap - pixelOffset) return false;
    return true;
}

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
