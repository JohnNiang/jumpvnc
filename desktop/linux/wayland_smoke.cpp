// SPDX-License-Identifier: GPL-2.0-or-later
#include "wayland_helpers.h"
#include <chrono>
#include <cmath>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>
#include <vector>

static uint64_t nowMs() {
    return std::chrono::duration_cast<std::chrono::milliseconds>(
               std::chrono::steady_clock::now().time_since_epoch())
        .count();
}

static void expect(bool cond, const char *msg) {
    if (!cond) {
        fprintf(stderr, "FAIL: %s\n", msg);
        std::exit(1);
    }
}

static void testTransforms() {
    // 2x3 buffer with distinct RGB pixels at each (x, y)
    // (0,0)=R=10, (1,0)=R=20
    // (0,1)=R=30, (1,1)=R=40
    // (0,2)=R=50, (1,2)=R=60
    const uint32_t bw = 2, bh = 3;
    std::vector<uint8_t> src(bw * bh * 4, 0);
    auto setPx = [&](uint32_t x, uint32_t y, uint8_t b, uint8_t g, uint8_t r) {
        size_t i = (y * bw + x) * 4;
        src[i + 0] = b;
        src[i + 1] = g;
        src[i + 2] = r;
        src[i + 3] = 255;
    };
    setPx(0, 0, 1, 2, 10);
    setPx(1, 0, 3, 4, 20);
    setPx(0, 1, 5, 6, 30);
    setPx(1, 1, 7, 8, 40);
    setPx(0, 2, 9, 10, 50);
    setPx(1, 2, 11, 12, 60);

    for (uint32_t t = 0; t <= 7; ++t) {
        int ow = 0, oh = 0;
        svncTransformedDimensions(bw, bh, t, ow, oh);
        if (svncTransformSwapsAxes(t)) {
            expect(ow == 3 && oh == 2, "swapped dimensions");
        } else {
            expect(ow == 2 && oh == 3, "unswapped dimensions");
        }
        std::vector<char> dst(static_cast<size_t>(ow) * oh * 4, 0);
        svncUntransformToBGRX(dst.data(), ow, oh, src.data(), bw, bh, bw * 4, t, false);
        auto redAt = [&](int x, int y) -> uint8_t {
            return static_cast<uint8_t>(dst[(static_cast<size_t>(y) * ow + x) * 4 + 2]);
        };
        if (t == kSvncTransformNormal) {
            expect(redAt(0, 0) == 10 && redAt(1, 2) == 60, "normal transform");
        } else if (t == kSvncTransform180) {
            expect(redAt(0, 0) == 60 && redAt(1, 2) == 10, "180 transform");
        } else if (t == kSvncTransform90) {
            // (x=0,y=0) -> src(0, 2)=50; (x=2,y=1) -> src(1, 0)=20
            expect(redAt(0, 0) == 50 && redAt(2, 1) == 20, "90 transform");
        } else if (t == kSvncTransform270) {
            // (x=0,y=0) -> src(1, 0)=20; (x=2,y=1) -> src(0, 2)=50
            expect(redAt(0, 0) == 20 && redAt(2, 1) == 50, "270 transform");
        } else if (t == kSvncTransformFlipped) {
            expect(redAt(0, 0) == 20 && redAt(1, 0) == 10, "flipped transform");
        } else if (t == kSvncTransformFlipped90) {
            expect(redAt(0, 0) == 10 && redAt(2, 1) == 60, "flipped 90 transform");
        } else if (t == kSvncTransformFlipped180) {
            expect(redAt(0, 0) == 50 && redAt(1, 2) == 20, "flipped 180 transform");
        } else if (t == kSvncTransformFlipped270) {
            expect(redAt(0, 0) == 60 && redAt(2, 1) == 10, "flipped 270 transform");
        }
    }

    // Verify swapRB
    std::vector<char> swapped(bw * bh * 4, 0);
    svncUntransformToBGRX(swapped.data(), bw, bh, src.data(), bw, bh, bw * 4, kSvncTransformNormal, true);
    expect(static_cast<uint8_t>(swapped[0]) == 10 && static_cast<uint8_t>(swapped[1]) == 2 &&
           static_cast<uint8_t>(swapped[2]) == 1, "swapRB normal");
}

static void testSenderAndPointerMapping() {
    expect(svncSanitizeDBusSender(":1.42") == "1_42", "sanitize sender :1.42");
    expect(svncSanitizeDBusSender(":1.100.2") == "1_100_2", "sanitize sender multi-dot");
    expect(svncSanitizeDBusSender(nullptr).empty(), "sanitize null sender");

    double lx = 0, ly = 0;
    svncMapLogicalPointer(1920, 1080, 3840, 2160, 1920, 1080, lx, ly);
    expect(std::fabs(lx - 960.0) < 1e-6 && std::fabs(ly - 540.0) < 1e-6, "2x HiDPI mapping");

    svncMapLogicalPointer(300, 150, 1920, 1080, 0, 0, lx, ly);
    expect(std::fabs(lx - 300.0) < 1e-6 && std::fabs(ly - 150.0) < 1e-6, "fallback 1x mapping");

    svncMapLogicalPointer(-10, 99999, 100, 100, 50, 50, lx, ly);
    expect(lx >= 0.0 && lx < 50.0 && ly > 49.0 && ly < 50.0, "clamped logical mapping");
}

static void testCursorBounds() {
    const size_t cSz = 32;
    const size_t bSz = 24;
    const size_t validPixels = 24 * 24 * 4;
    const size_t total = cSz + bSz + validPixels;
    expect(svncValidateCursorMetaBounds(total, cSz, bSz, cSz, 24, 24, 24 * 4, bSz), "valid cursor meta");
    expect(!svncValidateCursorMetaBounds(total - 1, cSz, bSz, cSz, 24, 24, 24 * 4, bSz), "truncated pixel data");
    expect(!svncValidateCursorMetaBounds(total, cSz, bSz, cSz - 4, 24, 24, 24 * 4, bSz), "overlapping bitmap_offset");
    expect(!svncValidateCursorMetaBounds(total, cSz, bSz, 0xffffffffu, 24, 24, 24 * 4, bSz), "overflow bitmap_offset");
    expect(!svncValidateCursorMetaBounds(total, cSz, bSz, cSz, 24, 24, 24 * 4 - 4, bSz), "stride too small");
    expect(!svncValidateCursorMetaBounds(total, cSz, bSz, cSz, 24, 24, 24 * 4, 0xffffffffu), "overflow pixelOffset");

    // Unified 384x384 cursor boundary checks (256, 257, 384 accepted; 385 rejected).
    auto checkSquare = [&](uint32_t dim, bool shouldPass, const char *label) {
        const size_t sz = cSz + bSz + static_cast<size_t>(dim) * dim * 4;
        expect(svncValidateCursorMetaBounds(sz, cSz, bSz, cSz, dim, dim, static_cast<int32_t>(dim * 4), bSz) == shouldPass,
               label);
    };
    checkSquare(256, true, "cursor 256x256 valid");
    checkSquare(257, true, "cursor 257x257 valid");
    checkSquare(384, true, "cursor 384x384 valid");
    checkSquare(385, false, "cursor 385x385 rejected");
    expect(!svncValidateCursorMetaBounds(cSz + bSz + 384 * 384 * 4 - 1, cSz, bSz, cSz, 384, 384, 384 * 4, bSz),
           "cursor 384x384 truncated rejected");
}

static void testPipeWireFrameBoundsAndMapOffset() {
    // Tight frame: 10x4, stride=40
    SvncPipeWireFrameBounds b{};
    b.bufW = 10;
    b.bufH = 4;
    b.cropX = 0;
    b.cropY = 0;
    b.cropW = 10;
    b.cropH = 4;
    b.stride = 40;
    b.chunkOffset = 0;
    b.chunkSize = 160;
    b.chunkFlags = 0;
    b.maxSize = 160;
    size_t req = 0;
    expect(svncValidatePipeWireFrameBounds(b, &req) && req == 160, "valid tight PipeWire frame");

    // Truncated chunkSize even though maxSize is large enough
    b.maxSize = 4096;
    b.chunkSize = 159;
    expect(!svncValidatePipeWireFrameBounds(b), "truncated chunkSize rejected");

    // Corrupted chunk flag rejected
    b.chunkSize = 160;
    b.chunkFlags = kSvncSpaChunkFlagCorrupted;
    expect(!svncValidatePipeWireFrameBounds(b), "SPA_CHUNK_FLAG_CORRUPTED rejected");
    b.chunkFlags = 0;

    // Row-end padding: bufW=10 (40B), stride=64 (24B padding per row), 4 rows.
    // Exact last byte read = 3 * 64 + 10 * 4 = 232 (omitting trailing padding on last row is valid).
    b.stride = 64;
    b.maxSize = 256;
    b.chunkSize = 256;
    expect(svncValidatePipeWireFrameBounds(b, &req) && req == 232, "padded frame full stride*h valid");
    b.chunkSize = 232;
    expect(svncValidatePipeWireFrameBounds(b, &req) && req == 232, "padded frame tight last row valid");
    b.chunkSize = 231;
    expect(!svncValidatePipeWireFrameBounds(b), "padded frame truncated by 1 byte rejected");

    // Cropped region with padding and non-zero chunkOffset:
    // crop=(2, 1, 5, 2), last byte = 2 * 64 + (2 + 5) * 4 = 156
    b.cropX = 2;
    b.cropY = 1;
    b.cropW = 5;
    b.cropH = 2;
    b.chunkOffset = 100;
    b.maxSize = 256; // avail = 156
    b.chunkSize = 156;
    expect(svncValidatePipeWireFrameBounds(b, &req) && req == 156, "cropped padded frame at exact buffer boundary");
    b.maxSize = 255; // avail = 155 < 156
    expect(!svncValidatePipeWireFrameBounds(b), "cropped frame exceeding maxSize-chunkOffset rejected");

    // Non-zero mapoffset alignment + real memfd_create mmap verification
    long rawPage = sysconf(_SC_PAGESIZE);
    size_t pageSize = rawPage > 0 ? static_cast<size_t>(rawPage) : 4096u;
    off_t alignedOff = 0;
    size_t delta = 0, mapLen = 0;
    const uint32_t mapOffset = static_cast<uint32_t>(pageSize + 128);
    const uint32_t chunkOffset = 64;
    const uint32_t maxSize = 512;
    expect(svncComputeMemFdMapWindow(mapOffset, maxSize, pageSize, alignedOff, delta, mapLen), "compute map window");
    expect(alignedOff == static_cast<off_t>(pageSize) && delta == 128 && mapLen == 128 + maxSize,
           "unaligned mapoffset splits into page-aligned offset + delta");

    int fd = memfd_create("svnc-pw-mapoff-test", MFD_CLOEXEC);
    expect(fd >= 0, "memfd_create for mapoffset test");
    const size_t fileLen = static_cast<size_t>(mapOffset) + maxSize;
    expect(ftruncate(fd, static_cast<off_t>(fileLen)) == 0, "ftruncate memfd");
    const uint8_t marker[4] = {0x11, 0x22, 0x33, 0x44};
    ssize_t wr = pwrite(fd, marker, sizeof(marker), static_cast<off_t>(mapOffset + chunkOffset));
    expect(wr == 4, "pwrite marker at mapoffset+chunkoffset");
    void *mapped = mmap(nullptr, mapLen, PROT_READ, MAP_SHARED, fd, alignedOff);
    close(fd);
    expect(mapped != MAP_FAILED, "mmap with aligned mapoffset");
    const uint8_t *srcBase = static_cast<const uint8_t *>(mapped) + delta + chunkOffset;
    expect(memcmp(srcBase, marker, sizeof(marker)) == 0, "mapped pixel bytes match mapoffset+chunkoffset");
    munmap(mapped, mapLen);
}

static void testPendingClipboardState() {
    SvncPendingClipboard clip;
    // 1. Copy text, then clear clipboard before client connects
    uint64_t g1 = clip.beginRead();
    expect(clip.completeRead(g1, "secret"), "complete initial clipboard read");
    expect(clip.dirty && clip.text == "secret", "clipboard pending before clear");
    clip.invalidate(); // cleared or non-text (e.g. image)
    expect(!clip.dirty && clip.text.empty(), "cleared clipboard drops pending text");

    // 2. Late async read from superseded generation must be ignored
    uint64_t g2 = clip.beginRead();
    uint64_t g3 = clip.invalidate(); // image copied while g2 read was still in flight
    (void)g3;
    expect(!clip.completeRead(g2, "stale text"), "late read after clear rejected");
    expect(!clip.dirty && clip.text.empty(), "late read does not restore stale text");

    // 3. New text selection supersedes earlier delayed read
    uint64_t g4 = clip.beginRead();
    uint64_t g5 = clip.beginRead();
    expect(!clip.completeRead(g4, "older"), "older read rejected after newer selection");
    expect(clip.completeRead(g5, "newer"), "current read accepted");
    expect(clip.dirty && clip.text == "newer", "current text marked dirty");

    // 4. Client handshaking (dirty still true) when session ends / clipboard clears
    clip.invalidate();
    expect(!clip.dirty && clip.text.empty(), "pending text cleared while client handshaking");
}

static void testWaylandOutputMatching() {
    SvncWaylandOutputIdentity dp1{"DP-1", "Dell U2720Q", "Dell Inc.", "DELL U2720Q"};
    SvncWaylandOutputIdentity hdmi1{"HDMI-A-1", "LG UltraFine", "LG", "27MD5KL"};
    SvncWaylandOutputIdentity dp1Replugged{"DP-1", "Dell U2720Q", "Dell Inc.", "DELL U2720Q"};
    SvncWaylandOutputIdentity dp1DifferentMonitor{"DP-1", "Samsung G7", "Samsung", "Odyssey G7"};
    SvncWaylandOutputIdentity unnamed{};

    expect(svncWaylandOutputMatches(dp1, dp1Replugged), "replugged original output matches");
    expect(!svncWaylandOutputMatches(dp1, hdmi1), "other monitor in dual-monitor setup does not match");
    expect(!svncWaylandOutputMatches(dp1, dp1DifferentMonitor), "different monitor on same port does not match");
    expect(!svncWaylandOutputMatches(unnamed, unnamed), "empty output identity never matches");

    // Fallback without wl_output v4 name
    SvncWaylandOutputIdentity legacyA{"", "", "Dell Inc.", "U2720Q"};
    SvncWaylandOutputIdentity legacyAReplug{"", "", "Dell Inc.", "U2720Q"};
    SvncWaylandOutputIdentity legacyB{"", "", "LG", "27MD5KL"};
    expect(svncWaylandOutputMatches(legacyA, legacyAReplug), "legacy make+model matches");
    expect(!svncWaylandOutputMatches(legacyA, legacyB), "legacy different make+model does not match");
}

static void testWaylandAutoFallback() {
    std::string err;

    // 1. Auto mode: protocols available + direct technical failure -> falls back to Portal ONCE
    int directCalls = 0, portalCalls = 0;
    auto sel = svncSelectAndInitWaylandBackend(
        SvncWaylandBackendMode::Auto, true, true,
        [] { return true; },
        [&] {
            ++directCalls;
            return SvncWaylandInitAttempt{false, SvncInitFailureKind::Technical, "no SHM format"};
        },
        [&] {
            ++portalCalls;
            return SvncWaylandInitAttempt{true, SvncInitFailureKind::None, {}};
        },
        err);
    expect(sel == SvncSelectedWaylandBackend::Portal && directCalls == 1 && portalCalls == 1,
           "auto technical direct failure falls back once to portal");

    // 2. Auto mode: direct rejected/stopped by user -> MUST NOT fall back to Portal
    directCalls = portalCalls = 0;
    sel = svncSelectAndInitWaylandBackend(
        SvncWaylandBackendMode::Auto, true, true,
        [] { return true; },
        [&] {
            ++directCalls;
            return SvncWaylandInitAttempt{false, SvncInitFailureKind::UserRejected, "stopped by user"};
        },
        [&] {
            ++portalCalls;
            return SvncWaylandInitAttempt{true, SvncInitFailureKind::None, {}};
        },
        err);
    expect(sel == SvncSelectedWaylandBackend::None && directCalls == 1 && portalCalls == 0,
           "auto user-rejected direct init does not fall back to portal");

    // 3. Explicit direct mode: technical failure -> respects user override, no Portal fallback
    directCalls = portalCalls = 0;
    sel = svncSelectAndInitWaylandBackend(
        SvncWaylandBackendMode::Direct, true, true,
        [] { return true; },
        [&] {
            ++directCalls;
            return SvncWaylandInitAttempt{false, SvncInitFailureKind::Technical, "timed out"};
        },
        [&] {
            ++portalCalls;
            return SvncWaylandInitAttempt{true, SvncInitFailureKind::None, {}};
        },
        err);
    expect(sel == SvncSelectedWaylandBackend::None && directCalls == 1 && portalCalls == 0,
           "explicit direct mode does not fall back to portal");

    // 4. Explicit portal mode skips direct completely
    directCalls = portalCalls = 0;
    sel = svncSelectAndInitWaylandBackend(
        SvncWaylandBackendMode::Portal, true, true,
        [] { return true; },
        [&] {
            ++directCalls;
            return SvncWaylandInitAttempt{true, SvncInitFailureKind::None, {}};
        },
        [&] {
            ++portalCalls;
            return SvncWaylandInitAttempt{true, SvncInitFailureKind::None, {}};
        },
        err);
    expect(sel == SvncSelectedWaylandBackend::Portal && directCalls == 0 && portalCalls == 1,
           "explicit portal mode skips direct");
}

static void testPortalLifecyclePolicy() {
    // 1. User stops sharing while unlocked -> StoppedByUser + stashed token expires after 2s; no auto-resume
    SvncPortalLifecycle lc;
    lc.state = SvncPortalState::Streaming;
    bool stashToken = false;
    bool promoteStashed = false;
    lc.onSessionClosed(false, 1000, stashToken);
    expect(lc.state == SvncPortalState::StoppedByUser && stashToken, "user stop enters StoppedByUser and stashes token");
    expect(!lc.expirePendingStopToken(2500), "stashed token does not expire before 2s window");
    expect(lc.expirePendingStopToken(3000), "stashed token expires after 2s window when no lock signal arrived");
    expect(!lc.onScreenLockChanged(true, 3500, false, false, promoteStashed) && !promoteStashed,
           "late lock after stop expiry does not promote StoppedByUser");
    expect(!lc.onScreenLockChanged(false, 5000, false, false, promoteStashed),
           "unlock does not resume user-stopped session");

    // 2. GNOME lock race: Session.Closed fires ~313ms BEFORE ScreenSaver.ActiveChanged(true)
    lc = SvncPortalLifecycle{};
    lc.state = SvncPortalState::Streaming;
    lc.onSessionClosed(false, 1000, stashToken);
    expect(lc.state == SvncPortalState::StoppedByUser && stashToken, "initial close stashes token");
    expect(!lc.onScreenLockChanged(true, 1350, false, true, promoteStashed) && promoteStashed,
           "ActiveChanged(true) within correlation window promotes to SuspendedForLock and keeps token");
    expect(lc.state == SvncPortalState::SuspendedForLock, "promoted state is SuspendedForLock");
    expect(!lc.onNewAuthenticatedClient(true), "no auth prompt while screen locked");
    expect(lc.onScreenLockChanged(false, 4000, true, false, promoteStashed),
           "unlock triggers single restore when token exists");
    expect(!lc.onScreenLockChanged(false, 4100, true, false, promoteStashed),
           "duplicate unlock does not re-trigger");

    // 3. KDE/standard lock: ActiveChanged(true) arrives BEFORE Session.Closed -> immediate SuspendedForLock
    lc = SvncPortalLifecycle{};
    lc.state = SvncPortalState::Streaming;
    lc.onScreenLockChanged(true, 1000, true, false, promoteStashed);
    stashToken = true;
    lc.onSessionClosed(true, 1100, stashToken);
    expect(lc.state == SvncPortalState::SuspendedForLock && !stashToken, "lock close preserves token immediately");
    expect(lc.onScreenLockChanged(false, 3000, true, false, promoteStashed), "unlock restores once");

    // 4. Denied within 2.5s (no waiting client) -> Denied, no client close; next client triggers fresh request
    lc = SvncPortalLifecycle{};
    lc.state = SvncPortalState::Starting;
    bool clearToken = false;
    lc.onAuthorizationDenied(false, clearToken);
    expect(lc.state == SvncPortalState::Denied && clearToken && !lc.takeCloseWaitingClients(),
           "early denial enters Denied without closing non-existent clients");
    expect(lc.onNewAuthenticatedClient(false), "next client reconnect re-requests authorization");

    // 5. Denied after 2.5s timeout (client waiting) -> closes waiting client; reconnect re-requests
    lc = SvncPortalLifecycle{};
    lc.state = SvncPortalState::Starting;
    lc.onAuthorizationDenied(true, clearToken);
    expect(lc.state == SvncPortalState::Denied && lc.takeCloseWaitingClients(),
           "late denial closes waiting clients");
    expect(!lc.takeCloseWaitingClients(), "closeWaitingClients is one-shot");
    expect(lc.onNewAuthenticatedClient(false), "reconnect after denial re-requests authorization");
}

static void testRestoreTokenStore() {
    char dirTmpl[] = "/tmp/svnc-wl-smoke-XXXXXX";
    char *dir = mkdtemp(dirTmpl);
    expect(dir != nullptr, "mkdtemp");
    std::string path = std::string(dir) + "/portal-restore-token";

    expect(svncReadRestoreToken(path).empty(), "missing token returns empty");
    expect(!svncWriteRestoreToken(path, "bad\ntoken"), "reject control char in token");
    expect(svncWriteRestoreToken(path, "tok-abc-123"), "write valid token");

    struct stat st{};
    expect(stat(path.c_str(), &st) == 0 && (st.st_mode & 0777) == 0600, "token file mode 0600");
    expect(svncReadRestoreToken(path) == "tok-abc-123", "read written token");

    // Atomic update
    expect(svncWriteRestoreToken(path, "tok-rotated-456"), "rotate token");
    expect(svncReadRestoreToken(path) == "tok-rotated-456", "read rotated token");

    // Reject group/world readable file
    expect(chmod(path.c_str(), 0644) == 0, "chmod 0644");
    expect(svncReadRestoreToken(path).empty(), "reject 0644 token file");

    // Reject symlink on read
    std::string symPath = std::string(dir) + "/sym-token";
    expect(chmod(path.c_str(), 0600) == 0, "chmod 0600");
    expect(symlink(path.c_str(), symPath.c_str()) == 0, "create symlink");
    expect(svncReadRestoreToken(symPath).empty(), "reject symlink on read");

    svncRemoveRestoreToken(symPath);
    svncRemoveRestoreToken(path);
    expect(svncReadRestoreToken(path).empty(), "removed token returns empty");
    rmdir(dir);
}

static void testNonBlockingWrite() {
    signal(SIGPIPE, SIG_IGN);
    int fds[2];
    expect(pipe2(fds, O_CLOEXEC) == 0, "pipe2");
    std::string msg = "hello wayland clipboard";
    expect(svncWriteAllNonBlocking(fds[1], msg, nowMs, 200), "write pipe");
    close(fds[1]);
    char buf[64]{};
    ssize_t n = read(fds[0], buf, sizeof(buf));
    close(fds[0]);
    expect(n == static_cast<ssize_t>(msg.size()) && std::string(buf, n) == msg, "read pipe matches");

    // Broken pipe returns false cleanly
    expect(pipe2(fds, O_CLOEXEC) == 0, "pipe2 broken");
    close(fds[0]);
    expect(!svncWriteAllNonBlocking(fds[1], msg, nowMs, 200), "broken pipe returns false");
    close(fds[1]);
}

int main() {
    testTransforms();
    testSenderAndPointerMapping();
    testCursorBounds();
    testPipeWireFrameBoundsAndMapOffset();
    testPendingClipboardState();
    testWaylandOutputMatching();
    testWaylandAutoFallback();
    testPortalLifecyclePolicy();
    testRestoreTokenStore();
    testNonBlockingWrite();
    printf("PASS: wayland-smoke (transforms, sender, pointer, cursor bounds 384, pipewire bounds/mapoffset, clipboard state, output matching, auto fallback, portal lifecycle, restore token, non-blocking write)\n");
    return 0;
}
