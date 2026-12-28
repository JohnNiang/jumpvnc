// SPDX-License-Identifier: GPL-2.0-or-later
#pragma once

#include <rfb/rfb.h>
#include <algorithm>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <map>
#include <memory>
#include <string>
#include <vector>

inline uint64_t svncMonotonicMillis() {
    return std::chrono::duration_cast<std::chrono::milliseconds>(
               std::chrono::steady_clock::now().time_since_epoch())
        .count();
}

inline constexpr size_t kClipboardLimit = 64 * 1024;

inline std::string svncLatin1ToUTF8(const char *data, size_t size) {
    std::string result;
    result.reserve(size);
    for (size_t i = 0; i < size; ++i) {
        unsigned char c = static_cast<unsigned char>(data[i]);
        if (c < 128) {
            result += static_cast<char>(c);
        } else {
            result += static_cast<char>(0xc0 | (c >> 6));
            result += static_cast<char>(0x80 | (c & 63));
        }
    }
    return result;
}

inline bool svncValidUTF8(const std::string &text) {
    for (size_t i = 0; i < text.size();) {
        unsigned char c = static_cast<unsigned char>(text[i++]);
        if (!c) return false;
        if (c < 128) continue;
        unsigned cp, count, minimum;
        if (c >= 0xc2 && c <= 0xdf) {
            cp = c & 31;
            count = 1;
            minimum = 128;
        } else if (c >= 0xe0 && c <= 0xef) {
            cp = c & 15;
            count = 2;
            minimum = 2048;
        } else if (c >= 0xf0 && c <= 0xf4) {
            cp = c & 7;
            count = 3;
            minimum = 65536;
        } else {
            return false;
        }
        if (i + count > text.size()) return false;
        while (count--) {
            unsigned char next = static_cast<unsigned char>(text[i++]);
            if ((next & 0xc0) != 0x80) return false;
            cp = (cp << 6) | (next & 63);
        }
        if (cp < minimum || cp > 0x10ffff || (cp >= 0xd800 && cp <= 0xdfff)) return false;
    }
    return true;
}

inline std::string svncUTF8ToLatin1(const std::string &text) {
    std::string result;
    result.reserve(text.size());
    for (size_t i = 0; i < text.size();) {
        unsigned char c = static_cast<unsigned char>(text[i++]);
        if (c < 128) {
            result += static_cast<char>(c);
        } else if (c < 0xc4 && i < text.size()) {
            result += static_cast<char>(
                ((c & 31) << 6) | (static_cast<unsigned char>(text[i++]) & 63));
        } else {
            result += '?';
            while (i < text.size() && (static_cast<unsigned char>(text[i]) & 0xc0) == 0x80) ++i;
        }
    }
    return result;
}

inline void svncApplyServerFormat(rfbScreenInfoPtr screen) {
    screen->serverFormat.redShift = 16;
    screen->serverFormat.greenShift = 8;
    screen->serverFormat.blueShift = 0;
    screen->serverFormat.redMax = screen->serverFormat.greenMax = screen->serverFormat.blueMax = 255;
    screen->serverFormat.depth = 24;
    screen->serverFormat.bigEndian = FALSE;
    auto it = rfbGetClientIterator(screen);
    while (auto cl = rfbClientIteratorNext(it)) screen->setTranslateFunction(cl);
    rfbReleaseClientIterator(it);
}

inline void svncResizeFramebuffer(rfbScreenInfoPtr screen, std::vector<char> &pixels, int width, int height) {
    if (width <= 0 || height <= 0 || (width == screen->width && height == screen->height)) return;
    auto it = rfbGetClientIterator(screen);
    while (auto cl = rfbClientIteratorNext(it)) {
        if (cl->state != rfbClientRec::RFB_NORMAL || cl->useNewFBSize) continue;
        if (rfbStatGetMessageCountRcvd(cl, rfbFramebufferUpdateRequest)) {
            rfbCloseClient(cl);
            continue;
        }
        // ServerInit precedes SetEncodings. Wait for the first request to decide.
        cl->newFBSizePending = TRUE;
        cl->clientFramebufferUpdateRequestHook = [](rfbClientPtr client, rfbFramebufferUpdateRequestMsg *) {
            client->clientFramebufferUpdateRequestHook = nullptr;
            if (!client->useNewFBSize) rfbCloseClient(client);
        };
    }
    rfbReleaseClientIterator(it);
    std::vector<char> resized(static_cast<size_t>(width) * height * 4);
    rfbNewFramebuffer(screen, resized.data(), width, height, 8, 3, 4);
    pixels.swap(resized);
    screen->cursorX = std::clamp(screen->cursorX, 0, width - 1);
    screen->cursorY = std::clamp(screen->cursorY, 0, height - 1);
    svncApplyServerFormat(screen);
}

inline void svncUpdateCursorPosition(rfbScreenInfoPtr screen, int rawX, int rawY) {
    if (!screen || screen->width <= 0 || screen->height <= 0) return;
    int x = std::clamp(rawX, 0, screen->width - 1);
    int y = std::clamp(rawY, 0, screen->height - 1);
    if (screen->cursorX != x || screen->cursorY != y) {
        screen->cursorX = x;
        screen->cursorY = y;
        auto it = rfbGetClientIterator(screen);
        while (auto cl = rfbClientIteratorNext(it)) cl->cursorWasMoved = TRUE;
        rfbReleaseClientIterator(it);
    }
}

inline void svncDiffAndCopyRegion(rfbScreenInfoPtr screen, std::vector<char> &pixels,
                                  const char *staged, int w, int h,
                                  int rx1, int ry1, int rx2, int ry2) {
    rx1 = std::clamp(rx1, 0, w);
    ry1 = std::clamp(ry1, 0, h);
    rx2 = std::clamp(rx2, 0, w);
    ry2 = std::clamp(ry2, 0, h);
    if (rx2 <= rx1 || ry2 <= ry1) return;
    for (int y = ry1; y < ry2; y += 64) {
        int bottom = std::min(y + 64, ry2);
        int run = -1;
        for (int x = rx1; x < rx2; x += 64) {
            int right = std::min(x + 64, rx2);
            const size_t rowBytes = static_cast<size_t>(right - x) * 4;
            bool changed = false;
            for (int row = y; row < bottom && !changed; ++row) {
                const size_t offset = (static_cast<size_t>(row) * w + x) * 4;
                changed = memcmp(pixels.data() + offset, staged + offset, rowBytes) != 0;
            }
            if (changed) {
                for (int row = y; row < bottom; ++row) {
                    const size_t offset = (static_cast<size_t>(row) * w + x) * 4;
                    memcpy(pixels.data() + offset, staged + offset, rowBytes);
                }
                if (run < 0) run = x;
            } else if (run >= 0) {
                rfbMarkRectAsModified(screen, run, y, x, bottom);
                run = -1;
            }
        }
        if (run >= 0) rfbMarkRectAsModified(screen, run, y, rx2, bottom);
    }
}

inline bool svncSetCursorFromBytes(rfbScreenInfoPtr screen, const uint8_t *src,
                                   uint32_t width, uint32_t height, int hotX, int hotY,
                                   bool swapRB, bool hasAlpha) {
    if (!screen || !src || !width || !height || width > 384 || height > 384) return false;
    // LibVNCServer's rfbSendCursorShape requires the entire 32-bit RichCursor,
    // row-padded mask and both headers to fit in a single update buffer.
    const uint32_t headers = sz_rfbFramebufferUpdateRectHeader + sz_rfbXCursorColors;
    const uint32_t longest = std::max(width, height);
    uint32_t w = width, h = height;
    for (uint32_t side = longest; headers + (4 * w + (w + 7) / 8) * h > UPDATE_BUF_SIZE;) {
        --side;
        w = std::max(1u, (width * side + longest / 2) / longest);
        h = std::max(1u, (height * side + longest / 2) / longest);
    }
    auto mapPixel = [](int pos, int from, int to) {
        return (2 * std::clamp(pos, 0, from - 1) + 1) * to / (2 * from);
    };
    const size_t count = static_cast<size_t>(w) * h;
    std::vector<uint8_t> scaled;
    if (w != width || h != height) {
        scaled.resize(count * 4);
        for (uint32_t y = 0; y < h; ++y) {
            const auto *row = src + mapPixel(y, h, height) * width * 4;
            for (uint32_t x = 0; x < w; ++x) {
                memcpy(scaled.data() + (y * w + x) * 4, row + mapPixel(x, w, width) * 4, 4);
            }
        }
        src = scaled.data();
    }
    std::vector<char> source(count, ' '), mask(count, ' ');
    for (size_t i = 0; i < count; ++i) {
        uint8_t a = hasAlpha ? src[i * 4 + 3] : 255;
        if (a) mask[i] = 'x';
    }
    auto shape = rfbMakeXCursor(w, h, source.data(), mask.data());
    if (!shape) return false;
    shape->richSource = static_cast<unsigned char *>(malloc(count * 4));
    if (!shape->richSource) {
        rfbFreeCursor(shape);
        return false;
    }
    for (size_t i = 0; i < count; ++i) {
        uint8_t b = swapRB ? src[i * 4 + 2] : src[i * 4 + 0];
        uint8_t g = src[i * 4 + 1];
        uint8_t r = swapRB ? src[i * 4 + 0] : src[i * 4 + 2];
        uint8_t a = hasAlpha ? src[i * 4 + 3] : 255;
        auto unpremul = [&](uint8_t v) -> unsigned char {
            return a ? static_cast<unsigned char>(std::min<unsigned>(255u, v * 255u / a)) : 0;
        };
        shape->richSource[i * 4 + 0] = unpremul(b);
        shape->richSource[i * 4 + 1] = unpremul(g);
        shape->richSource[i * 4 + 2] = unpremul(r);
        shape->richSource[i * 4 + 3] = 0;
    }
    shape->cleanupRichSource = TRUE;
    shape->xhot = mapPixel(hotX, width, w);
    shape->yhot = mapPixel(hotY, height, h);
    rfbSetCursor(screen, shape);
    return true;
}

// ExtendedClipboard stores the text per viewer between Notify and Request.
inline void svncClearClipboardCache(rfbClientPtr cl) {
    free(cl->extClipboardData);
    cl->extClipboardData = nullptr;
    cl->extClipboardDataSize = 0;
}

inline void svncSyncClipboard(rfbScreenInfoPtr screen, const std::string &utf8Text,
                              bool &dirty, bool &invalidated) {
    if (!dirty && !invalidated) return;
    // The library broadcast includes handshaking sockets. Delay until all clients authenticate.
    bool authenticated = true, hasViewer = false;
    auto it = rfbGetClientIterator(screen);
    while (auto cl = rfbClientIteratorNext(it)) {
        if (invalidated) svncClearClipboardCache(cl);
        if (cl->state != rfbClientRec::RFB_NORMAL) authenticated = false;
        // ServerInit precedes clipboard negotiation. Hold idle changes until a viewer has a frame.
        if (rfbStatGetMessageCountSent(cl, rfbFramebufferUpdate)) hasViewer = true;
    }
    rfbReleaseClientIterator(it);
    invalidated = false;
    if (!dirty || !hasViewer || !authenticated) return;
    std::string latin = svncUTF8ToLatin1(utf8Text);
    rfbSendServerCutTextUTF8(screen, const_cast<char *>(utf8Text.data()), static_cast<int>(utf8Text.size()),
                             latin.data(), static_cast<int>(latin.size()));
    dirty = false;
}

struct ClientInput {
    std::map<rfbKeySym, uint32_t> keys;
    unsigned buttons = 0;
    uint64_t created = svncMonotonicMillis();
    bool authenticated = false;

    struct PointerUpdate {
        bool move;
        unsigned pressed, released;
    };

    template<size_t N>
    PointerUpdate updatePointer(int mask, int x, int y, rfbScreenInfoPtr screen, unsigned (&owners)[N]) {
        const bool move = x >= 0 && y >= 0 && x < screen->width && y < screen->height;
        // A release can still carry coordinates from before a resize. Ignore new presses there.
        const unsigned next = static_cast<unsigned>(mask) & (move ? 127u : buttons);
        PointerUpdate update{move, next & ~buttons, buttons & ~next};
        buttons = next;
        // X11 tracks all seven buttons. Wayland handles wheel presses as discrete events.
        for (unsigned b = 0; b < N; ++b) {
            const unsigned bit = 1u << b;
            if ((update.pressed & bit) && owners[b]++ != 0) update.pressed &= ~bit;
            if ((update.released & bit) && (!owners[b] || --owners[b] != 0)) update.released &= ~bit;
        }
        return update;
    }
};

class DesktopBackend {
protected:
    bool viewOnly_ = false;

public:
    virtual ~DesktopBackend() = default;
    bool isViewOnly() const { return viewOnly_; }
    virtual const char *desktopName() const = 0;
    virtual const char *unavailableMessage() const = 0;
    virtual bool isAvailable() const { return true; }
    virtual bool init(bool viewOnly, int &width, int &height, std::string &error) = 0;
    virtual void shutdown() = 0;
    virtual bool processEvents(rfbScreenInfoPtr screen, std::vector<char> &pixels) = 0;
    virtual bool capture(rfbScreenInfoPtr screen, std::vector<char> &pixels) = 0;
    virtual void pollCursor(rfbScreenInfoPtr screen) = 0;
    virtual void onAuthenticatedClientsChanged(unsigned count, bool newClientAuthenticated) {
        (void)count;
        (void)newClientAuthenticated;
    }
    virtual bool shouldCloseWaitingClients() { return false; }
    virtual void sendKey(rfbBool down, rfbKeySym sym, rfbClientPtr cl, bool available) = 0;
    virtual void releaseKeys(rfbClientPtr cl) = 0;
    virtual void sendPointer(int mask, int x, int y, rfbClientPtr cl, bool available) = 0;
    virtual void setClipboardText(const std::string &utf8Text) = 0;
};

std::unique_ptr<DesktopBackend> createX11Backend();
#ifdef SVNC_HAVE_WAYLAND
bool waylandSupportsDirectCapture(bool viewOnly);
std::unique_ptr<DesktopBackend> createWaylandBackend();
#endif
#ifdef SVNC_HAVE_PORTAL
std::unique_ptr<DesktopBackend> createPortalBackend(const std::string &stateDir);
#endif
