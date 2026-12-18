// SPDX-License-Identifier: GPL-2.0-or-later
#pragma once

#include <rfb/rfb.h>
#include <chrono>
#include <cstddef>
#include <cstdint>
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
    if (width == screen->width && height == screen->height) return;
    auto it = rfbGetClientIterator(screen);
    while (auto cl = rfbClientIteratorNext(it)) {
        if (!cl->useNewFBSize) rfbCloseClient(cl);
    }
    rfbReleaseClientIterator(it);
    std::vector<char> resized(static_cast<size_t>(width) * height * 4);
    rfbNewFramebuffer(screen, resized.data(), width, height, 8, 3, 4);
    pixels.swap(resized);
    svncApplyServerFormat(screen);
}

inline void svncBroadcastClipboardIfReady(rfbScreenInfoPtr screen, const std::string &utf8Text, bool &dirty) {
    if (!dirty) return;
    // The library broadcast includes handshaking sockets. Delay until all clients authenticate.
    bool authenticated = true, hasClients = false;
    auto it = rfbGetClientIterator(screen);
    while (auto cl = rfbClientIteratorNext(it)) {
        hasClients = true;
        if (cl->state != rfbClientRec::RFB_NORMAL) authenticated = false;
    }
    rfbReleaseClientIterator(it);
    if (!hasClients || !authenticated) return;
    std::string latin = svncUTF8ToLatin1(utf8Text);
    rfbSendServerCutTextUTF8(screen, const_cast<char *>(utf8Text.data()), static_cast<int>(utf8Text.size()),
                             latin.data(), static_cast<int>(latin.size()));
    dirty = false;
}

struct ClientInput {
    std::map<rfbKeySym, uint32_t> keys;
    unsigned buttons = 0;
    uint64_t created = svncMonotonicMillis();
};

class DesktopBackend {
public:
    virtual ~DesktopBackend() = default;
    virtual const char *desktopName() const = 0;
    virtual const char *unavailableMessage() const = 0;
    virtual bool init(bool viewOnly, int &width, int &height, std::string &error) = 0;
    virtual void populateInitialFrame(std::vector<char> &pixels) = 0;
    virtual void shutdown() = 0;
    virtual bool processEvents(rfbScreenInfoPtr screen, std::vector<char> &pixels) = 0;
    virtual bool capture(rfbScreenInfoPtr screen, std::vector<char> &pixels) = 0;
    virtual void pollCursor(rfbScreenInfoPtr screen) = 0;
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
