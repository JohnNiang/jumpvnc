// SPDX-License-Identifier: GPL-2.0-or-later
#include "wayland_helpers.h"
#include <chrono>
#include <cmath>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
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
    expect(!svncValidateCursorMetaBounds(total, cSz, bSz, cSz, 257, 24, 257 * 4, bSz), "width > 256");
    expect(!svncValidateCursorMetaBounds(total, cSz, bSz, cSz, 24, 24, 24 * 4 - 4, bSz), "stride too small");
    expect(!svncValidateCursorMetaBounds(total, cSz, bSz, cSz, 24, 24, 24 * 4, 0xffffffffu), "overflow pixelOffset");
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
    testRestoreTokenStore();
    testNonBlockingWrite();
    printf("PASS: wayland-smoke (transforms, sender, pointer mapping, cursor bounds, restore token, non-blocking write)\n");
    return 0;
}
