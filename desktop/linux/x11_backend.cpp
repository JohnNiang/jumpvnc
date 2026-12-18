// SPDX-License-Identifier: GPL-2.0-or-later
// X11 desktop adapter. SSH, authorization, audit and file transfer belong to the Go Agent.
#include "backend.h"
#include <X11/Xatom.h>
#include <X11/XKBlib.h>
#include <X11/Xlib.h>
#include <X11/Xutil.h>
#include <X11/extensions/XTest.h>
#include <X11/extensions/Xfixes.h>
#include <X11/keysym.h>
#include <algorithm>
#include <cstdlib>
#include <cstring>
#include <map>
#include <string>
#include <vector>

namespace {

int gXError = 0;
int handleXError(Display *, XErrorEvent *e) {
    gXError = e->error_code;
    return 0; // A disappearing window/selection is recoverable; X connection loss remains fatal.
}

struct X11Clipboard {
    Display *display = nullptr;
    Window root = 0;
    Window window = 0;
    Atom selection = 0, utf8 = 0, targets = 0, property = 0;
    int fixesEvent = 0;
    bool pending = false, dirty = false, triedLatin = false;
    uint64_t deadline = 0;
    std::string text;

    bool init(Display *d, Window r) {
        display = d;
        root = r;
        int error;
        if (!XFixesQueryExtension(display, &fixesEvent, &error)) return false;
        selection = XInternAtom(display, "CLIPBOARD", False);
        utf8 = XInternAtom(display, "UTF8_STRING", False);
        targets = XInternAtom(display, "TARGETS", False);
        property = XInternAtom(display, "SVNC_CLIPBOARD", False);
        window = XCreateSimpleWindow(display, root, -1, -1, 1, 1, 0, 0, 0);
        XFixesSelectSelectionInput(display, window, selection,
            XFixesSetSelectionOwnerNotifyMask | XFixesSelectionWindowDestroyNotifyMask |
            XFixesSelectionClientCloseNotifyMask);
        fetch();
        return window != 0;
    }

    void destroy() {
        if (display && window) {
            XDestroyWindow(display, window);
            window = 0;
        }
    }

    void fetch(bool latin = false) {
        dirty = false;
        Window owner = XGetSelectionOwner(display, selection);
        if (owner == None || owner == window) {
            pending = false;
            return;
        }
        triedLatin = latin;
        pending = true;
        deadline = svncMonotonicMillis() + 2000;
        XDeleteProperty(display, window, property);
        XConvertSelection(display, selection, latin ? XA_STRING : utf8, property, window, CurrentTime);
        XFlush(display);
    }

    void setText(const std::string &utf8Text) {
        text = utf8Text;
        pending = false;
        dirty = false; // Do not echo a viewer's own clipboard back to it.
        XSetSelectionOwner(display, selection, window, CurrentTime);
        XFlush(display);
    }

    void event(const XEvent &event) {
        if (event.type == fixesEvent + XFixesSelectionNotify) {
            auto &selectionEvent = *reinterpret_cast<const XFixesSelectionNotifyEvent *>(&event);
            if (selectionEvent.owner != window) fetch();
        } else if (event.type == SelectionRequest) {
            const auto &request = event.xselectionrequest;
            XEvent reply{};
            reply.xselection = {SelectionNotify, 0, True, display, request.requestor,
                                request.selection, request.target, None, request.time};
            Atom destination = request.property == None ? request.target : request.property;
            if (request.selection == selection && XGetSelectionOwner(display, selection) == window) {
                if (request.target == targets) {
                    Atom supported[] = {targets, utf8, XA_STRING};
                    XChangeProperty(display, request.requestor, destination, XA_ATOM, 32,
                                    PropModeReplace, reinterpret_cast<unsigned char *>(supported), 3);
                    reply.xselection.property = destination;
                } else if (request.target == utf8 || request.target == XA_STRING) {
                    std::string content = request.target == utf8 ? text : svncUTF8ToLatin1(text);
                    XChangeProperty(display, request.requestor, destination, request.target, 8,
                        PropModeReplace, reinterpret_cast<const unsigned char *>(content.data()), content.size());
                    reply.xselection.property = destination;
                }
            }
            XSendEvent(display, request.requestor, False, 0, &reply);
            XFlush(display);
        } else if (event.type == SelectionNotify && pending &&
                   event.xselection.requestor == window && event.xselection.selection == selection) {
            if (event.xselection.property == None) {
                pending = false;
                if (!triedLatin) fetch(true);
                return;
            }
            Atom type;
            int format;
            unsigned long count, remaining;
            unsigned char *data = nullptr;
            int status = XGetWindowProperty(display, window, property, 0, kClipboardLimit / 4,
                                            True, AnyPropertyType, &type, &format, &count, &remaining, &data);
            pending = false;
            if (status == Success && format == 8 && !remaining && (type == utf8 || type == XA_STRING)) {
                std::string received = type == utf8
                    ? std::string(reinterpret_cast<char *>(data), count)
                    : svncLatin1ToUTF8(reinterpret_cast<char *>(data), count);
                if (received.size() <= kClipboardLimit && svncValidUTF8(received)) {
                    text = std::move(received);
                    dirty = true;
                }
            }
            if (data) XFree(data);
            XDeleteProperty(display, window, property);
        }
    }

    void poll(rfbScreenInfoPtr screen) {
        if (pending && svncMonotonicMillis() > deadline) pending = false;
        svncBroadcastClipboardIfReady(screen, text, dirty);
    }
};

class X11Backend final : public DesktopBackend {
public:
    const char *desktopName() const override {
        return "JumpVNC Server / LibVNCServer / Linux X11";
    }

    const char *unavailableMessage() const override {
        return "capture.unavailable: waiting for X11 display recovery";
    }

    bool init(bool viewOnly, int &width, int &height, std::string &error) override {
        viewOnly_ = viewOnly;
        display_ = XOpenDisplay(nullptr);
        if (!display_) {
            error = "Cannot open X11 DISPLAY; run as the logged-in desktop user with XAUTHORITY.";
            return false;
        }
        XSetErrorHandler(handleXError);
        root_ = DefaultRootWindow(display_);
        int event, err, major, minor;
        if (!XTestQueryExtension(display_, &event, &err, &major, &minor) ||
            !dimensions(width, height) || !clipboard_.init(display_, root_)) {
            error = "A TrueColor X11 desktop with XTEST and XFIXES is required.";
            shutdown();
            return false;
        }
        return true;
    }

    void populateInitialFrame(std::vector<char> &) override {}

    void shutdown() override {
        clipboard_.destroy();
        if (display_) {
            XCloseDisplay(display_);
            display_ = nullptr;
        }
    }

    bool processEvents(rfbScreenInfoPtr screen, std::vector<char> &) override {
        while (XPending(display_)) {
            XEvent e;
            XNextEvent(display_, &e);
            clipboard_.event(e);
        }
        clipboard_.poll(screen);
        return true;
    }

    bool capture(rfbScreenInfoPtr screen, std::vector<char> &pixels) override {
        int width, height;
        if (!dimensions(width, height)) return false;
        svncResizeFramebuffer(screen, pixels, width, height);
        XSync(display_, False);
        gXError = 0;
        XImage *image = XGetImage(display_, root_, 0, 0, width, height, AllPlanes, ZPixmap);
        if (!image || gXError) {
            if (image) XDestroyImage(image);
            return false;
        }
        bool direct = image->bits_per_pixel == 32 && image->byte_order == LSBFirst &&
                      image->red_mask == 0xff0000 && image->green_mask == 0xff00 && image->blue_mask == 0xff;
        auto component = [](unsigned long pixel, unsigned long mask) {
            if (!mask) return 0ul;
            while (!(mask & 1)) {
                mask >>= 1;
                pixel >>= 1;
            }
            return ((pixel & mask) * 255 / mask);
        };
        std::vector<char> converted;
        if (!direct) {
            converted.resize(static_cast<size_t>(width) * height * 4);
            for (int y = 0; y < height; ++y) {
                for (int x = 0; x < width; ++x) {
                    unsigned long pixel = XGetPixel(image, x, y);
                    char *out = converted.data() + (static_cast<size_t>(y) * width + x) * 4;
                    out[0] = static_cast<char>(component(pixel, image->blue_mask));
                    out[1] = static_cast<char>(component(pixel, image->green_mask));
                    out[2] = static_cast<char>(component(pixel, image->red_mask));
                    out[3] = 0;
                }
            }
        }
        const char *data = direct ? image->data : converted.data();
        size_t stride = direct ? static_cast<size_t>(image->bytes_per_line) : static_cast<size_t>(width) * 4;
        for (int y = 0; y < height; y += 64) {
            int bottom = std::min(y + 64, height), run = -1;
            for (int x = 0; x < width; x += 64) {
                int right = std::min(x + 64, width);
                bool changed = false;
                for (int row = y; row < bottom && !changed; ++row) {
                    changed = memcmp(pixels.data() + (static_cast<size_t>(row) * width + x) * 4,
                                     data + row * stride + x * 4, (right - x) * 4) != 0;
                }
                if (changed) {
                    for (int row = y; row < bottom; ++row) {
                        memcpy(pixels.data() + (static_cast<size_t>(row) * width + x) * 4,
                               data + row * stride + x * 4, (right - x) * 4);
                    }
                    if (run < 0) run = x;
                } else if (run >= 0) {
                    rfbMarkRectAsModified(screen, run, y, x, bottom);
                    run = -1;
                }
            }
            if (run >= 0) rfbMarkRectAsModified(screen, run, y, width, bottom);
        }
        XDestroyImage(image);
        return true;
    }

    void pollCursor(rfbScreenInfoPtr screen) override {
        XFixesCursorImage *image = XFixesGetCursorImage(display_);
        if (!image) return;
        int x = std::clamp(static_cast<int>(image->x), 0, screen->width - 1);
        int y = std::clamp(static_cast<int>(image->y), 0, screen->height - 1);
        if (screen->cursorX != x || screen->cursorY != y) {
            screen->cursorX = x;
            screen->cursorY = y;
            auto it = rfbGetClientIterator(screen);
            while (auto cl = rfbClientIteratorNext(it)) cl->cursorWasMoved = TRUE;
            rfbReleaseClientIterator(it);
        }
        if (cursorSerial_ != image->cursor_serial && image->width && image->height &&
            image->width <= 256 && image->height <= 256) {
            size_t count = static_cast<size_t>(image->width) * image->height;
            std::vector<char> source(count, ' '), mask(count, ' ');
            for (size_t i = 0; i < count; ++i) {
                if ((image->pixels[i] >> 24) & 255) mask[i] = 'x';
            }
            auto shape = rfbMakeXCursor(image->width, image->height, source.data(), mask.data());
            if (shape) {
                shape->richSource = static_cast<unsigned char *>(malloc(count * 4));
                if (shape->richSource) {
                    for (size_t i = 0; i < count; ++i) {
                        unsigned long p = image->pixels[i], alpha = (p >> 24) & 255;
                        for (int c = 0; c < 3; ++c) {
                            shape->richSource[i * 4 + c] = static_cast<unsigned char>(
                                alpha ? std::min(255ul, ((p >> (8 * c)) & 255) * 255 / alpha) : 0);
                        }
                        shape->richSource[i * 4 + 3] = 0;
                    }
                    shape->cleanupRichSource = TRUE;
                    shape->xhot = std::min(image->xhot, static_cast<unsigned short>(image->width - 1));
                    shape->yhot = std::min(image->yhot, static_cast<unsigned short>(image->height - 1));
                    rfbSetCursor(screen, shape);
                    cursorSerial_ = image->cursor_serial;
                } else {
                    rfbFreeCursor(shape);
                }
            }
        }
        XFree(image);
    }

    void releaseKeys(rfbClientPtr cl) override {
        if (!cl->clientData) return;
        auto &state = *static_cast<ClientInput *>(cl->clientData);
        for (auto entry : state.keys) {
            auto code = static_cast<KeyCode>(entry.second);
            if (--keyOwners_[code] == 0) {
                XTestFakeKeyEvent(display_, code, False, CurrentTime);
                keyOwners_.erase(code);
            }
        }
        state.keys.clear();
        for (unsigned b = 0; b < 7; ++b) {
            if ((state.buttons & (1u << b)) && buttonOwners_[b] && --buttonOwners_[b] == 0) {
                XTestFakeButtonEvent(display_, b + 1, False, CurrentTime);
            }
        }
        state.buttons = 0;
        XFlush(display_);
    }

    void sendKey(rfbBool down, rfbKeySym sym, rfbClientPtr cl, bool available) override {
        if (!available || viewOnly_ || cl->viewOnly || !cl->clientData) return;
        auto &state = *static_cast<ClientInput *>(cl->clientData);
        auto held = state.keys.find(sym);
        if (!down) {
            if (held != state.keys.end()) {
                auto code = static_cast<KeyCode>(held->second);
                state.keys.erase(held);
                if (--keyOwners_[code] == 0) {
                    XTestFakeKeyEvent(display_, code, False, CurrentTime);
                    keyOwners_.erase(code);
                }
            }
        } else {
            KeyCode code = held == state.keys.end() ? XKeysymToKeycode(display_, sym)
                                                    : static_cast<KeyCode>(held->second);
            if (!code) return; // Unmapped Unicode characters can be pasted through UTF-8 clipboard.
            if (held == state.keys.end()) {
                state.keys[sym] = code;
                ++keyOwners_[code];
            }
            XkbStateRec kb{};
            XkbGetState(display_, XkbUseCoreKbd, &kb);
            bool shifted = XkbKeycodeToKeysym(display_, code, kb.group, 0) != sym &&
                           XkbKeycodeToKeysym(display_, code, kb.group, 1) == sym && !(kb.mods & ShiftMask);
            KeyCode shift = XKeysymToKeycode(display_, XK_Shift_L);
            if (shifted && shift) XTestFakeKeyEvent(display_, shift, True, CurrentTime);
            XTestFakeKeyEvent(display_, code, True, CurrentTime);
            if (shifted && shift) XTestFakeKeyEvent(display_, shift, False, CurrentTime);
        }
        XFlush(display_);
    }

    void sendPointer(int mask, int x, int y, rfbClientPtr cl, bool available) override {
        if (!available || viewOnly_ || cl->viewOnly || !cl->clientData || x < 0 || y < 0 ||
            x >= cl->screen->width || y >= cl->screen->height) return;
        auto &state = *static_cast<ClientInput *>(cl->clientData);
        XTestFakeMotionEvent(display_, DefaultScreen(display_), x, y, CurrentTime);
        for (unsigned b = 0; b < 7; ++b) {
            if ((static_cast<unsigned>(mask) ^ state.buttons) & (1u << b)) {
                bool down = mask & (1u << b);
                bool emit = down ? buttonOwners_[b]++ == 0 : buttonOwners_[b] && --buttonOwners_[b] == 0;
                if (emit) XTestFakeButtonEvent(display_, b + 1, down, CurrentTime);
            }
        }
        state.buttons = static_cast<unsigned>(mask) & 127u;
        XFlush(display_);
        rfbDefaultPtrAddEvent(mask, x, y, cl);
    }

    void setClipboardText(const std::string &utf8Text) override {
        clipboard_.setText(utf8Text);
    }

private:
    bool dimensions(int &width, int &height) {
        XWindowAttributes attributes{};
        if (!XGetWindowAttributes(display_, root_, &attributes) || attributes.visual->c_class != TrueColor)
            return false;
        width = attributes.width;
        height = attributes.height;
        return width > 0 && height > 0 && width <= 16384 && height <= 16384 &&
               static_cast<size_t>(width) * height <= 64 * 1024 * 1024;
    }

    Display *display_ = nullptr;
    Window root_ = 0;
    bool viewOnly_ = false;
    X11Clipboard clipboard_;
    std::map<KeyCode, unsigned> keyOwners_;
    unsigned buttonOwners_[7]{};
    unsigned long cursorSerial_ = ~0ul;
};

} // namespace

std::unique_ptr<DesktopBackend> createX11Backend() {
    return std::make_unique<X11Backend>();
}
