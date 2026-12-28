// SPDX-License-Identifier: GPL-2.0-or-later
#include "backend.h"
#include "wayland_helpers.h"
#include <chrono>
#include <cmath>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <sys/mman.h>
#include <sys/socket.h>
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

static void testWaylandKeyOwners() {
    SvncWaylandKeyOwners owners;
    ClientInput first, second;
    constexpr uint32_t ctrl = 0xffe3, ctrlCode = 37, aCode = 38;
    expect(owners.press(first.keys, ctrl, ctrlCode, true), "first Ctrl press reaches XKB");
    expect(!owners.press(first.keys, ctrl, ctrlCode, true), "suppress repeated Ctrl press");
    expect(!owners.press(second.keys, ctrl, ctrlCode, true) && second.keys.size() == 1,
           "second viewer owns Ctrl without another XKB press");
    expect(!owners.release(first.keys, first.keys.begin()) && first.keys.empty(),
           "first viewer releasing Ctrl keeps it pressed");
    expect(owners.release(second.keys, second.keys.begin()) && owners.counts.empty(),
           "last viewer releases Ctrl once");

    expect(owners.press(first.keys, ctrl, ctrlCode, true), "Ctrl works again after release");
    expect(owners.press(first.keys, 'a', aCode, false) && owners.press(first.keys, 'a', aCode, false) &&
           owners.press(first.keys, 'A', aCode, false) && first.keys.size() == 2,
           "ordinary repeats and changed Shift level share one physical key");
    unsigned releases = 0;
    while (!first.keys.empty()) {
        if (owners.release(first.keys, first.keys.begin())) ++releases;
    }
    expect(releases == 2 && owners.counts.empty(), "disconnect releases each held physical key once");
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

static void testPointerResize() {
    rfbScreenInfo screen{};
    screen.width = 1920;
    screen.height = 1080;
    ClientInput first, second;
    unsigned owners[3]{};
    constexpr unsigned left = 1, right = 4, wheel = 8;
    auto update = first.updatePointer(left | right, 1800, 900, &screen, owners);
    expect(update.move && update.pressed == (left | right), "start drag inside old screen");
    update = second.updatePointer(left, 1800, 900, &screen, owners);
    expect(!update.pressed && owners[0] == 2, "second viewer shares the held button");

    screen.width = 1280;
    screen.height = 720;
    update = first.updatePointer(right | wheel, 1800, 900, &screen, owners);
    expect(!update.move && !update.pressed && !update.released && first.buttons == right && owners[0] == 1,
           "outside screen only drop this viewer's left button without scrolling");
    update = second.updatePointer(right | wheel, 1280, 0, &screen, owners);
    expect(!update.move && !update.pressed && update.released == left && !second.buttons && !owners[0],
           "last viewer releases left without pressing right or scrolling");
    update = first.updatePointer(0, 0, 720, &screen, owners);
    expect(!update.move && update.released == right && !owners[2], "release remaining drag beyond bottom edge");
    update = first.updatePointer(wheel, 1279, 719, &screen, owners);
    expect(update.move && update.pressed == wheel, "next valid wheel press still works");

    unsigned x11Owners[7]{};
    ClientInput x11;
    x11.updatePointer(left | wheel, 0, 0, &screen, x11Owners);
    update = x11.updatePointer(right, -1, 0, &screen, x11Owners);
    expect(!update.move && !update.pressed && update.released == (left | wheel) &&
           !x11Owners[0] && !x11Owners[3], "release X11 mouse and wheel buttons without a new click");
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

static void testCursorEncoding(rfbClientPtr cl) {
    auto screen = cl->screen;
    std::vector<uint8_t> pixels(384 * 384 * 4, 0);
    // A 384x384 source maps pixel (194,194) to the center of the 88x88 RichCursor.
    auto *color = pixels.data() + (194 * 384 + 194) * 4;
    color[0] = 128;
    color[3] = 128;
    expect(svncSetCursorFromBytes(screen, pixels.data(), 384, 384, 194, 383, true, true),
           "set maximum-size cursor");
    auto shape = screen->cursor;
    expect(shape->width == 88 && shape->height == 88 && shape->xhot == 44 && shape->yhot == 87,
           "scale cursor and hotspot to the largest square that fits the RFB buffer");
    expect(shape->mask[44 * 11 + 5] == 0x08 && shape->richSource[(44 * 88 + 44) * 4 + 2] == 255,
           "scale the mask and unpremultiplied color together");
    cl->useRichCursorEncoding = TRUE;
    expect(rfbSendCursorShape(cl), "send large RichCursor through LibVNCServer");
    cl->useRichCursorEncoding = FALSE;

    expect(svncSetCursorFromBytes(screen, pixels.data(), 384, 192, 383, -1, false, false) &&
           screen->cursor->width == 125 && screen->cursor->height == 63 &&
           screen->cursor->xhot == 124 && screen->cursor->yhot == 0,
           "preserve non-square cursor proportions and clamp the hotspot");
    expect(svncSetCursorFromBytes(screen, pixels.data(), 256, 24, 127, 10, false, true) &&
           screen->cursor->width == 256 && screen->cursor->height == 24 &&
           screen->cursor->xhot == 127 && screen->cursor->yhot == 10,
           "leave fitting cursors unchanged");
}

static void testPipeWireBatch() {
    struct Buffer {
        int pixels, cursor;
    };
    Buffer image{1, 0}, motion{0, 2}, next{3, 0};
    Buffer *buffers[] = {&image, &motion, &next};
    unsigned read = 0, queued = 2, returned = 0;
    int pixels = 0, cursor = 0;
    auto drain = [&] {
        svncProcessPipeWireBatch(
            [&] { return read < queued ? buffers[read++] : nullptr; },
            [&](Buffer *b) {
                expect(b == buffers[returned++], "consume each PipeWire buffer once in order");
                if (b->pixels) pixels = b->pixels;
                if (b->cursor) cursor = b->cursor;
                queued = 3; // Another image becomes available when we return the first buffer.
            });
    };
    drain();
    expect(returned == 2 && pixels == 1 && cursor == 2, "cursor-only tail retains the only desktop image");
    drain();
    drain();
    expect(returned == 3 && pixels == 3 && cursor == 2, "next batch advances pixels without losing the cursor");
}

static void testPipeWireRefresh() {
    bool pending = false;
    expect(!svncTakePipeWireRefresh(pending, false, true), "ordinary frame uses damage");
    expect(!svncTakePipeWireRefresh(pending, true, false) && pending, "invalid frame defers refresh");
    expect(!svncTakePipeWireRefresh(pending, false, false) && pending, "cursor-only buffer keeps refresh");
    expect(svncTakePipeWireRefresh(pending, false, true) && !pending, "next pixel frame refreshes once");
    expect(svncTakePipeWireRefresh(pending, true, true) && !pending, "dropped frame forces latest full copy");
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
    b.stride = -40;
    expect(!svncValidatePipeWireFrameBounds(b), "negative PipeWire stride rejected");
    b.stride = 40;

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

static void testWaylandFrameState() {
    SvncWaylandFrameState state;
    expect(state.updateConstraints(1920, 1080, 0, true) && state.configured() && !state.published,
           "valid Wayland constraints alone cannot expose probe pixels");
    state.published = true;
    expect(!state.updateConstraints(1920, 1080, 0, true) && state.published,
           "repeated constraints retain a live frame");
    expect(state.updateConstraints(1920, 1080, 0, false) && !state.configured() && !state.published,
           "no supported SHM format invalidates the old frame");
    expect(state.updateConstraints(1920, 1080, 0, true) && !state.published,
           "restoring constraints requires a fresh frame");
    state.published = true;
    expect(state.updateConstraints(1920, 1080, 1, true) && !state.published,
           "format change invalidates prior pixels");
    state.published = true;
    expect(state.updateConstraints(1280, 720, 1, true) && !state.published,
           "size change invalidates prior pixels");
    expect(state.updateConstraints(0, 720, 1, true) && !state.configured(),
           "a missing Wayland buffer size must not inherit the previous batch");
    expect(state.updateConstraints(kSvncMaxDimension + 1, 1, 1, true) && !state.configured(),
           "oversized Wayland dimension rejected");
    expect(state.updateConstraints(16384, 16384, 1, true) && !state.configured(),
           "oversized Wayland pixel count rejected");

    state.updateConstraints(1920, 1080, 1, true);
    state.published = true;
    expect(state.updateConstraints(11520, 6480, 1, true) && !state.configured() && !state.published,
           "oversized PipeWire renegotiation must retire the previous geometry");
    expect(state.updateConstraints(8192, 8192, 1, true) && state.configured() && !state.published,
           "PipeWire accepts the pixel limit but still requires fresh pixels");
    state.published = true;
    expect(state.updateConstraints(0, 0, 0, false) && !state.configured() && !state.published,
           "withdrawing the PipeWire format invalidates the frame");
    expect(state.updateConstraints(8192, 8192, 1, true) && state.configured() && !state.published,
           "renegotiating the same format after withdrawal requires a fresh frame");
}

static void testWaylandOutputMatching() {
    SvncWaylandOutputIdentity dp1{"DP-1", "Dell U2720Q", "Dell Inc.", "DELL U2720Q"};
    SvncWaylandOutputIdentity hdmi1{"HDMI-A-1", "LG UltraFine", "LG", "27MD5KL"};
    SvncWaylandOutputIdentity dp1Replugged{"DP-1", "Dell U2720Q", "Dell Inc.", "DELL U2720Q"};
    SvncWaylandOutputIdentity dp1DifferentMonitor{"DP-1", "Samsung G7", "Samsung", "Odyssey G7"};
    SvncWaylandOutputIdentity dp1SameModel{"DP-1", "Dell U2720Q #2", "Dell Inc.", "DELL U2720Q"};
    SvncWaylandOutputIdentity unnamed{};

    expect(svncWaylandOutputMatches(dp1, dp1Replugged), "replugged original output matches");
    expect(!svncWaylandOutputMatches(dp1, hdmi1), "other monitor in dual-monitor setup does not match");
    expect(!svncWaylandOutputMatches(dp1, dp1DifferentMonitor), "different monitor on same port does not match");
    expect(!svncWaylandOutputMatches(dp1, dp1SameModel), "same port and model with conflicting description");
    expect(!svncWaylandOutputMatches(dp1, {"DP-1", "", "", ""}), "missing monitor identity on the same port");
    expect(!svncWaylandOutputMatches(unnamed, unnamed), "empty output identity never matches");

    // With both displays unplugged, reconnecting the second alone must not resume sharing.
    SvncWaylandOutputIdentity legacyA{"", "", "Dell Inc.", "U2720Q"};
    SvncWaylandOutputIdentity legacyAReplug{"", "", "Dell Inc.", "U2720Q"};
    SvncWaylandOutputIdentity legacyB{"", "", "LG", "27MD5KL"};
    expect(!svncWaylandOutputMatches(legacyA, legacyAReplug), "make/model cannot distinguish identical monitors");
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
            return SvncWaylandInitAttempt{false, "no SHM format"};
        },
        [&] {
            ++portalCalls;
            return SvncWaylandInitAttempt{true, {}};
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
            return SvncWaylandInitAttempt{true, {}};
        },
        [&] {
            ++portalCalls;
            return SvncWaylandInitAttempt{true, {}};
        },
        err);
    expect(sel == SvncSelectedWaylandBackend::Direct && directCalls == 1 && portalCalls == 0,
           "stopped direct backend stays alive without portal fallback");

    // 3. Explicit direct mode: technical failure -> respects user override, no Portal fallback
    directCalls = portalCalls = 0;
    sel = svncSelectAndInitWaylandBackend(
        SvncWaylandBackendMode::Direct, true, true,
        [] { return true; },
        [&] {
            ++directCalls;
            return SvncWaylandInitAttempt{false, "timed out"};
        },
        [&] {
            ++portalCalls;
            return SvncWaylandInitAttempt{true, {}};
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
            return SvncWaylandInitAttempt{true, {}};
        },
        [&] {
            ++portalCalls;
            return SvncWaylandInitAttempt{true, {}};
        },
        err);
    expect(sel == SvncSelectedWaylandBackend::Portal && directCalls == 0 && portalCalls == 1,
           "explicit portal mode skips direct");
}

static void testClipboardCache(rfbClientPtr cl) {
    SvncPendingClipboard clip;
    auto sync = [&] { svncSyncClipboard(cl->screen, clip.text, clip.dirty, clip.invalidated); };
    cl->enableExtendedClipboard = TRUE;
    cl->extClipboardUserCap = rfbExtendedClipboard_Notify | rfbExtendedClipboard_Provide;
    cl->extClipboardMaxUnsolicitedSize = 0;
    clip.completeRead(clip.beginRead(), "first");
    sync();
    expect(clip.dirty && !cl->extClipboardData, "wait for the first framebuffer update before Notify");
    rfbStatRecordMessageSent(cl, rfbFramebufferUpdate, 0, 0);
    sync();
    expect(!clip.dirty && cl->extClipboardDataSize == 6, "Notify caches the text for a later Request");
    clip.invalidate();
    sync();
    expect(!cl->extClipboardData && !cl->extClipboardDataSize, "clear revokes the outstanding notification");
    clip.completeRead(clip.beginRead(), "second");
    sync();
    expect(cl->extClipboardDataSize == 7, "new selection can be requested");
    clip.beginRead();
    sync();
    expect(!cl->extClipboardData && !cl->extClipboardDataSize, "replacement revokes old text before read finishes");
    cl->enableExtendedClipboard = FALSE;
}

static void testRfbClient() {
    int argc = 1;
    char name[] = "wayland-smoke";
    char *argv[] = {name, nullptr};
    auto screen = rfbGetScreen(&argc, argv, 16, 12, 8, 3, 4);
    expect(screen != nullptr, "RFB screen");
    std::vector<char> pixels(16 * 12 * 4);
    screen->frameBuffer = pixels.data();
    int fds[2];
    expect(socketpair(AF_UNIX, SOCK_STREAM, 0, fds) == 0, "RFB socketpair");
    auto cl = rfbNewClient(screen, fds[0]);
    expect(cl != nullptr, "RFB client");
    testCursorEncoding(cl);
    svncResizeFramebuffer(screen, pixels, 20, 16);
    expect(cl->sock != RFB_INVALID_SOCKET && !cl->newFBSizePending, "resize before ServerInit");

    cl->state = rfbClientRec::RFB_NORMAL;
    testClipboardCache(cl);
    svncResizeFramebuffer(screen, pixels, 24, 20);
    expect(cl->sock != RFB_INVALID_SOCKET, "keep new client before SetEncodings");
    const uint8_t negotiate[] = {rfbSetEncodings, 0, 0, 1, 0xff, 0xff, 0xff, 0x21,
                                 rfbFramebufferUpdateRequest, 0, 0, 0, 0, 0, 0, 20, 0, 16};
    expect(write(fds[1], negotiate, sizeof(negotiate)) == sizeof(negotiate), "RFB negotiation");
    rfbProcessClientMessage(cl);
    rfbProcessClientMessage(cl);
    expect(cl->sock != RFB_INVALID_SOCKET && cl->useNewFBSize && cl->newFBSizePending,
           "deliver the pending resize after NewFBSize negotiation");
    expect(rfbSendFramebufferUpdate(cl, cl->modifiedRegion) && !cl->newFBSizePending,
           "send resize before pixels");
    cl->useNewFBSize = FALSE;
    svncResizeFramebuffer(screen, pixels, 28, 24);
    expect(cl->sock == RFB_INVALID_SOCKET, "legacy viewer still reconnects on resize");
    rfbClientConnectionGone(cl);
    close(fds[1]);
    rfbScreenCleanup(screen);
}

static void testPortalLifecyclePolicy() {
    SvncPortalLifecycle lc;
    lc.state = SvncPortalState::Streaming;
    lc.onSessionClosed();
    expect(lc.state == SvncPortalState::StoppedByUser, "unlocked stop is final");
    expect(!lc.onPipeWireError(true) && lc.state == SvncPortalState::StoppedByUser &&
           !lc.takeCloseWaitingClients(), "teardown stream error does not override user stop");
    expect(!lc.onScreenLockChanged(true, true), "immediate lock cannot reclassify a stop");
    expect(!lc.onNewAuthenticatedClient(true), "no auth prompt while screen locked");
    expect(!lc.onScreenLockChanged(false, true), "unlock cannot resume stopped sharing");
    expect(lc.onNewAuthenticatedClient(false), "explicit reconnect can request authorization");

    lc.state = SvncPortalState::Streaming;
    lc.onScreenLockChanged(true, true);
    lc.onSessionClosed();
    expect(lc.state == SvncPortalState::SuspendedForLock, "known lock suspends sharing");
    expect(lc.onScreenLockChanged(false, true), "unlock restores once");
    expect(!lc.onScreenLockChanged(false, true), "duplicate unlock does not re-trigger");

    lc.onScreenLockChanged(true, true);
    lc.onSessionClosed();
    expect(lc.onNewAuthenticatedClient(false) && !lc.screenLocked, "reconnect checks for missed unlock");

    lc.state = SvncPortalState::Starting;
    lc.onSessionClosed();
    expect(lc.state == SvncPortalState::Denied && lc.takeCloseWaitingClients(),
           "Closed before cancellation response disconnects waiting viewers");
    expect(lc.onNewAuthenticatedClient(false), "reconnect requests fresh authorization");

    lc.state = SvncPortalState::Starting;
    lc.onAuthorizationDenied();
    expect(lc.state == SvncPortalState::Denied && lc.takeCloseWaitingClients(),
           "late denial closes waiting clients");
    expect(!lc.takeCloseWaitingClients(), "closeWaitingClients is one-shot");
    expect(lc.onNewAuthenticatedClient(false), "reconnect after denial re-requests authorization");

    lc.state = SvncPortalState::Streaming;
    expect(lc.onPipeWireError(true) && lc.state == SvncPortalState::Failed &&
           lc.takeCloseWaitingClients(), "stream failure disconnects current viewers");
    expect(!lc.takeCloseWaitingClients() && !lc.onScreenLockChanged(false, true),
           "stream failure does not disconnect twice or prompt on unlock");

    lc.state = SvncPortalState::Streaming;
    expect(lc.onPipeWireError(false) && lc.state == SvncPortalState::Failed &&
           !lc.takeCloseWaitingClients(), "idle stream failure leaves the next viewer connected");
    expect(lc.onNewAuthenticatedClient(false), "first viewer after idle failure can request authorization");

    lc.state = SvncPortalState::Streaming;
    lc.onScreenLockChanged(true, true);
    expect(lc.onPipeWireError(true) && lc.state == SvncPortalState::SuspendedForLock &&
           !lc.takeCloseWaitingClients(), "locked stream failure preserves viewers");
    expect(lc.onScreenLockChanged(false, true), "unlock restores the interrupted stream with a token");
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
    testWaylandKeyOwners();
    testSenderAndPointerMapping();
    testPointerResize();
    testCursorBounds();
    testPipeWireBatch();
    testPipeWireRefresh();
    testPipeWireFrameBoundsAndMapOffset();
    testPendingClipboardState();
    testWaylandFrameState();
    testWaylandOutputMatching();
    testWaylandAutoFallback();
    testRfbClient();
    testPortalLifecyclePolicy();
    testRestoreTokenStore();
    testNonBlockingWrite();
    printf("PASS: wayland-smoke (transforms, sender, key owners, pointer resize, cursor bounds 384, PipeWire batch/format/bounds, clipboard state, output matching, auto fallback, RFB resize, portal lifecycle, restore token, non-blocking write)\n");
    return 0;
}
