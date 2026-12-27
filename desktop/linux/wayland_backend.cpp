// SPDX-License-Identifier: GPL-2.0-or-later
// Native Wayland desktop adapter using ext-image-copy-capture-v1,
// zwp-virtual-keyboard-v1, zwlr-virtual-pointer-v1 and ext-data-control-v1.
#include "backend.h"
#include "wayland_helpers.h"

#include <wayland-client.h>
#include <xkbcommon/xkbcommon.h>
#include <linux/input-event-codes.h>

#include "ext-data-control-v1-client-protocol.h"
#include "ext-image-capture-source-v1-client-protocol.h"
#include "ext-image-copy-capture-v1-client-protocol.h"
#include "virtual-keyboard-unstable-v1-client-protocol.h"
#include "wlr-virtual-pointer-unstable-v1-client-protocol.h"

#include <algorithm>
#include <cerrno>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <map>
#include <poll.h>
#include <set>
#include <string>
#include <sys/mman.h>
#include <unistd.h>
#include <vector>

namespace {

constexpr const char *kClipboardSentinelMime = "application/x-jumpvnc-internal";

struct Rect {
    int x = 0, y = 0, w = 0, h = 0;
};

struct ShmBuffer {
    wl_buffer *buffer = nullptr;
    void *data = nullptr;
    size_t size = 0;
    uint32_t width = 0;
    uint32_t height = 0;
    uint32_t stride = 0;
    uint32_t format = 0;

    ~ShmBuffer() { destroy(); }

    void destroy() {
        if (buffer) {
            wl_buffer_destroy(buffer);
            buffer = nullptr;
        }
        if (data && data != MAP_FAILED) {
            munmap(data, size);
            data = nullptr;
        }
        size = width = height = stride = format = 0;
    }

    bool allocate(wl_shm *shm, uint32_t w, uint32_t h, uint32_t fmt) {
        destroy();
        if (!shm || !w || !h || w > kSvncMaxDimension || h > kSvncMaxDimension ||
            static_cast<size_t>(w) * h > kSvncMaxPixels) {
            return false;
        }
        uint32_t st = w * 4;
        size_t sz = static_cast<size_t>(st) * h;
        int fd = memfd_create("svnc-wl-shm", MFD_CLOEXEC);
        if (fd < 0) return false;
        if (ftruncate(fd, static_cast<off_t>(sz)) != 0) {
            close(fd);
            return false;
        }
        void *mem = mmap(nullptr, sz, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
        if (mem == MAP_FAILED) {
            close(fd);
            return false;
        }
        wl_shm_pool *pool = wl_shm_create_pool(shm, fd, static_cast<int32_t>(sz));
        close(fd);
        if (!pool) {
            munmap(mem, sz);
            return false;
        }
        wl_buffer *buf = wl_shm_pool_create_buffer(pool, 0, static_cast<int32_t>(w),
                                                   static_cast<int32_t>(h),
                                                   static_cast<int32_t>(st), fmt);
        wl_shm_pool_destroy(pool);
        if (!buf) {
            munmap(mem, sz);
            return false;
        }
        buffer = buf;
        data = mem;
        size = sz;
        width = w;
        height = h;
        stride = st;
        format = fmt;
        return true;
    }
};

bool pickSupportedShmFormat(const std::vector<uint32_t> &formats, uint32_t &chosen) {
    const uint32_t preferred[] = {
        WL_SHM_FORMAT_XRGB8888,
        WL_SHM_FORMAT_ARGB8888,
        WL_SHM_FORMAT_XBGR8888,
        WL_SHM_FORMAT_ABGR8888,
    };
    for (uint32_t candidate : preferred) {
        if (std::find(formats.begin(), formats.end(), candidate) != formats.end()) {
            chosen = candidate;
            return true;
        }
    }
    return false;
}

bool pickCursorShmFormat(const std::vector<uint32_t> &formats, uint32_t &chosen) {
    const uint32_t preferred[] = {
        WL_SHM_FORMAT_ARGB8888,
        WL_SHM_FORMAT_ABGR8888,
        WL_SHM_FORMAT_XRGB8888,
        WL_SHM_FORMAT_XBGR8888,
    };
    for (uint32_t candidate : preferred) {
        if (std::find(formats.begin(), formats.end(), candidate) != formats.end()) {
            chosen = candidate;
            return true;
        }
    }
    return false;
}

bool isRedBlueSwapped(uint32_t fmt) {
    return fmt == WL_SHM_FORMAT_XBGR8888 || fmt == WL_SHM_FORMAT_ABGR8888;
}

struct KeyMapping {
    xkb_keycode_t keycode = 0;
    xkb_level_index_t level = 0;
};

class WaylandBackend final : public DesktopBackend {
public:
    ~WaylandBackend() override { shutdown(); }

    const char *desktopName() const override {
        return "JumpVNC Server / LibVNCServer / Linux Wayland";
    }

    const char *unavailableMessage() const override {
        switch (captureState_) {
        case CaptureState::OutputDisconnected:
            return "capture.unavailable: shared Wayland output disconnected; waiting for original output to reconnect";
        case CaptureState::StoppedByUser:
            return "capture.unavailable: Wayland capture stopped by user or compositor";
        default:
            return "capture.unavailable: waiting for Wayland output recovery";
        }
    }

    bool isAvailable() const override {
        return captureState_ == CaptureState::Active && captureSession_ != nullptr &&
               captureReady_ && !captureStopped_;
    }

    bool initRejectedByUser() const override {
        return initRejectedByUser_;
    }

    bool init(bool viewOnly, int &width, int &height, std::string &error) override {
        viewOnly_ = viewOnly;
        initRejectedByUser_ = false;
        display_ = wl_display_connect(nullptr);
        if (!display_) {
            error = "Cannot connect to Wayland display; run as the logged-in desktop user with WAYLAND_DISPLAY.";
            return false;
        }
        registry_ = wl_display_get_registry(display_);
        if (!registry_) {
            error = "Cannot get Wayland registry.";
            shutdown();
            return false;
        }
        wl_registry_add_listener(registry_, &kRegistryListener, this);
        wl_display_roundtrip(display_);
        wl_display_roundtrip(display_); // Receive seat capabilities & output metadata.

        if (!shm_ || !captureSourceMgr_ || !captureMgr_) {
            error = "Wayland compositor must support wl_shm, ext-image-capture-source-v1, and ext-image-copy-capture-v1.";
            shutdown();
            return false;
        }
        if (outputs_.empty()) {
            error = "No active Wayland outputs found.";
            shutdown();
            return false;
        }
        if (!viewOnly_) {
            if (!virtualKeyboardMgr_ || !virtualPointerMgr_ || !seat_) {
                fprintf(stderr, "wayland.input: virtual keyboard/pointer protocols unavailable; continuing view-only.\n");
            } else {
                initVirtualKeyboard();
            }
        }
        if (dataControlMgr_ && seat_) {
            initClipboard();
        }
        if (!startCaptureOnOutput(*outputs_.front())) {
            error = "Failed to initialize Wayland screen capture session.";
            shutdown();
            return false;
        }
        if (!waitForInitialFrame(5000)) {
            if (captureState_ == CaptureState::StoppedByUser) {
                initRejectedByUser_ = true;
                error = "Wayland capture session was stopped by the user or compositor.";
            } else if (noSupportedShmFormat_) {
                error = "Wayland compositor advertised no supported SHM capture format.";
            } else {
                error = "Timed out waiting for initial Wayland capture frame.";
            }
            shutdown();
            return false;
        }
        svncTransformedDimensions(frameBuf_.width, frameBuf_.height, frameTransform_, width, height);
        return true;
    }

    void populateInitialFrame(std::vector<char> &pixels) override {
        if (!frameBuf_.data || !frameBuf_.width || !frameBuf_.height) return;
        int outW = 0, outH = 0;
        svncTransformedDimensions(frameBuf_.width, frameBuf_.height, frameTransform_, outW, outH);
        const size_t expected = static_cast<size_t>(outW) * outH * 4;
        if (pixels.size() != expected) return;
        svncUntransformToBGRX(pixels.data(), outW, outH,
                              static_cast<const uint8_t *>(frameBuf_.data),
                              frameBuf_.width, frameBuf_.height, frameBuf_.stride,
                              frameTransform_, isRedBlueSwapped(frameBuf_.format));
        frameReady_ = false;
        frameDamages_.clear();
    }

    void shutdown() override {
        destroyCaptureSession();
        captureState_ = CaptureState::Idle;
        capturedOutputId_ = {};
        otherOutputsAtDisconnect_.clear();
        stoppedOutputName_ = 0;
        destroyClipboard();
        destroyVirtualInput();
        if (pointer_) {
            wl_pointer_destroy(pointer_);
            pointer_ = nullptr;
        }
        for (auto &out : outputs_) {
            if (out && out->output) wl_output_destroy(out->output);
        }
        outputs_.clear();
        if (dataControlMgr_) {
            ext_data_control_manager_v1_destroy(dataControlMgr_);
            dataControlMgr_ = nullptr;
        }
        if (virtualPointerMgr_) {
            zwlr_virtual_pointer_manager_v1_destroy(virtualPointerMgr_);
            virtualPointerMgr_ = nullptr;
        }
        if (virtualKeyboardMgr_) {
            zwp_virtual_keyboard_manager_v1_destroy(virtualKeyboardMgr_);
            virtualKeyboardMgr_ = nullptr;
        }
        if (captureMgr_) {
            ext_image_copy_capture_manager_v1_destroy(captureMgr_);
            captureMgr_ = nullptr;
        }
        if (captureSourceMgr_) {
            ext_output_image_capture_source_manager_v1_destroy(captureSourceMgr_);
            captureSourceMgr_ = nullptr;
        }
        if (seat_) {
            wl_seat_destroy(seat_);
            seat_ = nullptr;
        }
        if (shm_) {
            wl_shm_destroy(shm_);
            shm_ = nullptr;
        }
        if (registry_) {
            wl_registry_destroy(registry_);
            registry_ = nullptr;
        }
        if (display_) {
            wl_display_disconnect(display_);
            display_ = nullptr;
        }
    }

    bool processEvents(rfbScreenInfoPtr screen, std::vector<char> &pixels) override {
        if (!pumpWaylandNonBlocking()) return false;
        if (captureState_ == CaptureState::StoppedByUser && captureSession_) {
            destroyCaptureSession();
        }
        pollClipboardRead();
        svncBroadcastClipboardIfReady(screen, pendingClipboard_.text, pendingClipboard_.dirty);
        if (screen && screen->clientHead && captureState_ == CaptureState::Active) {
            applyReadyFrame(screen, pixels);
            applyCursorUpdates(screen);
        }
        return true;
    }

    bool capture(rfbScreenInfoPtr screen, std::vector<char> &pixels) override {
        if (needFallbackPaintCursors_) {
            needFallbackPaintCursors_ = false;
            if (captureState_ == CaptureState::Active) {
                OutputInfo *current = findOutputByGlobalName(activeOutputName_);
                if (current) {
                    startCaptureOnOutput(*current);
                } else {
                    enterOutputDisconnected(activeOutputName_);
                }
            }
        }
        if (captureState_ == CaptureState::StoppedByUser) {
            if (captureSession_) destroyCaptureSession();
            return false;
        }
        if (captureState_ == CaptureState::OutputDisconnected) {
            OutputInfo *reconnected = findReconnectedOriginalOutput();
            if (!reconnected || !startCaptureOnOutput(*reconnected)) {
                return false;
            }
            fprintf(stderr, "wayland.output: original output reconnected; resuming capture\n");
        }
        if (captureState_ != CaptureState::Active || !captureSession_) return false;
        if (captureReady_ && !frameInFlight_) {
            submitCaptureFrame();
        }
        applyReadyFrame(screen, pixels);
        return captureReady_ && !captureStopped_;
    }

    void pollCursor(rfbScreenInfoPtr screen) override {
        if (captureState_ != CaptureState::Active) return;
        if (cursorCaptureSession_ && cursorConstraintsReady_ && !cursorFrameInFlight_ && cursorInside_) {
            submitCursorFrame();
        }
        applyCursorUpdates(screen);
    }

    void releaseKeys(rfbClientPtr cl) override {
        if (!cl->clientData) return;
        auto &state = *static_cast<ClientInput *>(cl->clientData);
        const uint32_t ts = static_cast<uint32_t>(svncMonotonicMillis());
        bool modsChanged = false;
        for (auto entry : state.keys) {
            xkb_keycode_t kc = static_cast<xkb_keycode_t>(entry.second);
            if (keyOwners_[kc] && --keyOwners_[kc] == 0) {
                if (virtualKeyboard_ && kc >= 8) {
                    zwp_virtual_keyboard_v1_key(virtualKeyboard_, ts, kc - 8, WL_KEYBOARD_KEY_STATE_RELEASED);
                }
                if (xkbState_ && isModifierKeysym(entry.first)) {
                    xkb_state_update_key(xkbState_, kc, XKB_KEY_UP);
                    modsChanged = true;
                }
                keyOwners_.erase(kc);
            }
        }
        if (modsChanged) sendModifiers();
        state.keys.clear();

        bool pointerChanged = false;
        for (unsigned b = 0; b < 3; ++b) {
            if ((state.buttons & (1u << b)) && buttonOwners_[b] && --buttonOwners_[b] == 0) {
                if (virtualPointer_) {
                    zwlr_virtual_pointer_v1_button(virtualPointer_, ts, buttonCode(b),
                                                   WL_POINTER_BUTTON_STATE_RELEASED);
                    pointerChanged = true;
                }
            }
        }
        if (pointerChanged && virtualPointer_) zwlr_virtual_pointer_v1_frame(virtualPointer_);
        state.buttons = 0;
        if (display_) wl_display_flush(display_);
    }

    void sendKey(rfbBool down, rfbKeySym sym, rfbClientPtr cl, bool available) override {
        if (!available || captureState_ != CaptureState::Active || viewOnly_ || cl->viewOnly ||
            !cl->clientData || !virtualKeyboard_ || !xkbState_) return;
        auto &state = *static_cast<ClientInput *>(cl->clientData);
        const uint32_t ts = static_cast<uint32_t>(svncMonotonicMillis());
        auto held = state.keys.find(sym);

        if (!down) {
            // If Shift was released before the letter key, the release keysym may differ
            // in case/level from the press keysym (e.g. 'A' down, Shift up, 'a' up).
            // Match by physical keycode as a fallback so keys never get stuck repeating.
            if (held == state.keys.end()) {
                auto mapIt = keysymMap_.find(sym);
                if (mapIt != keysymMap_.end()) {
                    for (auto it = state.keys.begin(); it != state.keys.end(); ++it) {
                        if (it->second == mapIt->second.keycode) {
                            held = it;
                            break;
                        }
                    }
                }
            }
            if (held != state.keys.end()) {
                rfbKeySym pressedSym = held->first;
                xkb_keycode_t kc = static_cast<xkb_keycode_t>(held->second);
                state.keys.erase(held);
                if (keyOwners_[kc] && --keyOwners_[kc] == 0) {
                    if (kc >= 8) {
                        zwp_virtual_keyboard_v1_key(virtualKeyboard_, ts, kc - 8, WL_KEYBOARD_KEY_STATE_RELEASED);
                    }
                    if (isModifierKeysym(pressedSym)) {
                        xkb_state_update_key(xkbState_, kc, XKB_KEY_UP);
                        sendModifiers();
                    }
                    keyOwners_.erase(kc);
                }
            }
        } else {
            KeyMapping mapping{};
            if (held != state.keys.end()) {
                mapping.keycode = static_cast<xkb_keycode_t>(held->second);
                auto it = keysymMap_.find(sym);
                if (it != keysymMap_.end()) mapping.level = it->second.level;
            } else {
                auto it = keysymMap_.find(sym);
                if (it == keysymMap_.end() || it->second.keycode < 8) return;
                mapping = it->second;
                // Avoid double-counting if this client already holds the same physical keycode under another level.
                bool alreadyHeldKeycode = false;
                for (const auto &entry : state.keys) {
                    if (entry.second == mapping.keycode) {
                        alreadyHeldKeycode = true;
                        break;
                    }
                }
                if (!alreadyHeldKeycode) {
                    state.keys[sym] = mapping.keycode;
                    ++keyOwners_[mapping.keycode];
                }
            }

            const bool isMod = isModifierKeysym(sym);
            const bool shiftActive =
                xkb_state_mod_name_is_active(xkbState_, XKB_MOD_NAME_SHIFT, XKB_STATE_MODS_EFFECTIVE) > 0;
            const bool needTempShift = !isMod && mapping.level == 1 && !shiftActive && shiftLeftKeycode_ >= 8;

            if (needTempShift) {
                zwp_virtual_keyboard_v1_key(virtualKeyboard_, ts, shiftLeftKeycode_ - 8,
                                            WL_KEYBOARD_KEY_STATE_PRESSED);
                xkb_state_update_key(xkbState_, shiftLeftKeycode_, XKB_KEY_DOWN);
                sendModifiers();
            }

            zwp_virtual_keyboard_v1_key(virtualKeyboard_, ts, mapping.keycode - 8,
                                        WL_KEYBOARD_KEY_STATE_PRESSED);
            if (isMod) {
                xkb_state_update_key(xkbState_, mapping.keycode, XKB_KEY_DOWN);
                sendModifiers();
            }

            if (needTempShift) {
                zwp_virtual_keyboard_v1_key(virtualKeyboard_, ts, shiftLeftKeycode_ - 8,
                                            WL_KEYBOARD_KEY_STATE_RELEASED);
                xkb_state_update_key(xkbState_, shiftLeftKeycode_, XKB_KEY_UP);
                sendModifiers();
            }
        }
        wl_display_flush(display_);
    }

    void sendPointer(int mask, int x, int y, rfbClientPtr cl, bool available) override {
        if (!available || captureState_ != CaptureState::Active || viewOnly_ || cl->viewOnly ||
            !cl->clientData || !virtualPointer_ ||
            x < 0 || y < 0 || x >= cl->screen->width || y >= cl->screen->height) {
            return;
        }
        auto &state = *static_cast<ClientInput *>(cl->clientData);
        const uint32_t ts = static_cast<uint32_t>(svncMonotonicMillis());
        zwlr_virtual_pointer_v1_motion_absolute(
            virtualPointer_, ts,
            static_cast<uint32_t>(x), static_cast<uint32_t>(y),
            static_cast<uint32_t>(cl->screen->width), static_cast<uint32_t>(cl->screen->height));

        // Regular mouse buttons (left, middle, right)
        for (unsigned b = 0; b < 3; ++b) {
            if ((static_cast<unsigned>(mask) ^ state.buttons) & (1u << b)) {
                bool down = (mask & (1u << b)) != 0;
                bool emit = down ? buttonOwners_[b]++ == 0 : (buttonOwners_[b] && --buttonOwners_[b] == 0);
                if (emit) {
                    zwlr_virtual_pointer_v1_button(
                        virtualPointer_, ts, buttonCode(b),
                        down ? WL_POINTER_BUTTON_STATE_PRESSED : WL_POINTER_BUTTON_STATE_RELEASED);
                }
            }
        }
        // Scroll wheel buttons (bits 3..6: up, down, left, right)
        for (unsigned b = 3; b < 7; ++b) {
            bool down = (mask & (1u << b)) != 0;
            bool wasDown = (state.buttons & (1u << b)) != 0;
            if (down && !wasDown) {
                uint32_t axis = (b <= 4) ? WL_POINTER_AXIS_VERTICAL_SCROLL : WL_POINTER_AXIS_HORIZONTAL_SCROLL;
                int32_t step = (b == 3 || b == 5) ? -1 : 1;
                zwlr_virtual_pointer_v1_axis_source(virtualPointer_, WL_POINTER_AXIS_SOURCE_WHEEL);
                zwlr_virtual_pointer_v1_axis_discrete(virtualPointer_, ts, axis, wl_fixed_from_int(step * 15), step);
            }
        }
        state.buttons = static_cast<unsigned>(mask) & 127u;
        zwlr_virtual_pointer_v1_frame(virtualPointer_);
        wl_display_flush(display_);
        rfbDefaultPtrAddEvent(mask, x, y, cl);
    }

    void setClipboardText(const std::string &utf8Text) override {
        if (!dataControlMgr_ || !dataDevice_) return;
        invalidatePendingClipboard();

        auto *holder = new ClipboardSourceHolder{this, nullptr, utf8Text};
        holder->source = ext_data_control_manager_v1_create_data_source(dataControlMgr_);
        if (!holder->source) {
            delete holder;
            return;
        }
        activeSources_.insert(holder);
        ext_data_control_source_v1_add_listener(holder->source, &kDataSourceListener, holder);
        ext_data_control_source_v1_offer(holder->source, "text/plain;charset=utf-8");
        ext_data_control_source_v1_offer(holder->source, "UTF8_STRING");
        ext_data_control_source_v1_offer(holder->source, "text/plain");
        ext_data_control_source_v1_offer(holder->source, kClipboardSentinelMime);
        ext_data_control_device_v1_set_selection(dataDevice_, holder->source);
        wl_display_flush(display_);
    }

private:
    enum class CaptureState {
        Idle,
        Active,
        OutputDisconnected,
        StoppedByUser,
    };

    struct OutputInfo {
        WaylandBackend *backend = nullptr;
        uint32_t globalName = 0;
        wl_output *output = nullptr;
        SvncWaylandOutputIdentity identity;
        bool done = false;
    };

    struct ClipboardSourceHolder {
        WaylandBackend *backend = nullptr;
        ext_data_control_source_v1 *source = nullptr;
        std::string text;
    };

    struct OfferInfo {
        WaylandBackend *backend = nullptr;
        ext_data_control_offer_v1 *offer = nullptr;
        std::vector<std::string> mimes;
    };

    static uint32_t buttonCode(unsigned b) {
        switch (b) {
        case 0: return BTN_LEFT;
        case 1: return BTN_MIDDLE;
        case 2: return BTN_RIGHT;
        default: return BTN_LEFT;
        }
    }

    static bool isModifierKeysym(rfbKeySym sym) {
        switch (sym) {
        case XKB_KEY_Shift_L:
        case XKB_KEY_Shift_R:
        case XKB_KEY_Control_L:
        case XKB_KEY_Control_R:
        case XKB_KEY_Alt_L:
        case XKB_KEY_Alt_R:
        case XKB_KEY_Meta_L:
        case XKB_KEY_Meta_R:
        case XKB_KEY_Super_L:
        case XKB_KEY_Super_R:
        case XKB_KEY_Caps_Lock:
        case XKB_KEY_Num_Lock:
        case XKB_KEY_ISO_Level3_Shift:
            return true;
        default:
            return false;
        }
    }

    void initVirtualKeyboard() {
        xkbContext_ = xkb_context_new(XKB_CONTEXT_NO_FLAGS);
        if (!xkbContext_) {
            fprintf(stderr, "wayland.keyboard: xkb_context_new failed\n");
            return;
        }
        xkbKeymap_ = xkb_keymap_new_from_names(xkbContext_, nullptr, XKB_KEYMAP_COMPILE_NO_FLAGS);
        if (!xkbKeymap_) {
            fprintf(stderr, "wayland.keyboard: xkb_keymap_new_from_names failed\n");
            return;
        }
        xkbState_ = xkb_state_new(xkbKeymap_);
        if (!xkbState_) return;

        char *keymapStr = xkb_keymap_get_as_string(xkbKeymap_, XKB_KEYMAP_FORMAT_TEXT_V1);
        if (!keymapStr) return;
        const size_t keymapSize = strlen(keymapStr) + 1;
        int fd = memfd_create("svnc-xkb-keymap", MFD_CLOEXEC);
        if (fd < 0) {
            free(keymapStr);
            return;
        }
        bool writtenOk = (ftruncate(fd, static_cast<off_t>(keymapSize)) == 0);
        if (writtenOk) {
            size_t total = 0;
            while (total < keymapSize) {
                ssize_t n = write(fd, keymapStr + total, keymapSize - total);
                if (n > 0) {
                    total += static_cast<size_t>(n);
                } else if (n < 0 && errno == EINTR) {
                    continue;
                } else {
                    writtenOk = false;
                    break;
                }
            }
        }
        free(keymapStr);
        if (!writtenOk) {
            close(fd);
            return;
        }

        virtualKeyboard_ = zwp_virtual_keyboard_manager_v1_create_virtual_keyboard(virtualKeyboardMgr_, seat_);
        if (virtualKeyboard_) {
            zwp_virtual_keyboard_v1_keymap(virtualKeyboard_, WL_KEYBOARD_KEYMAP_FORMAT_XKB_V1, fd,
                                           static_cast<uint32_t>(keymapSize));
            buildKeysymMap();
        }
        close(fd);
    }

    void buildKeysymMap() {
        keysymMap_.clear();
        shiftLeftKeycode_ = 0;
        const xkb_keycode_t minKc = xkb_keymap_min_keycode(xkbKeymap_);
        const xkb_keycode_t maxKc = xkb_keymap_max_keycode(xkbKeymap_);
        for (xkb_level_index_t level = 0; level < 2; ++level) {
            for (xkb_keycode_t kc = minKc; kc <= maxKc; ++kc) {
                const xkb_keysym_t *syms = nullptr;
                int count = xkb_keymap_key_get_syms_by_level(xkbKeymap_, kc, 0, level, &syms);
                if (count != 1 || !syms) continue;
                xkb_keysym_t sym = syms[0];
                if (sym == XKB_KEY_NoSymbol) continue;
                if (sym == XKB_KEY_Shift_L && !shiftLeftKeycode_) shiftLeftKeycode_ = kc;
                if (keysymMap_.find(sym) == keysymMap_.end()) {
                    keysymMap_[sym] = KeyMapping{kc, level};
                }
            }
        }
    }

    void sendModifiers() {
        if (!virtualKeyboard_ || !xkbState_) return;
        uint32_t depressed = xkb_state_serialize_mods(xkbState_, XKB_STATE_MODS_DEPRESSED);
        uint32_t latched = xkb_state_serialize_mods(xkbState_, XKB_STATE_MODS_LATCHED);
        uint32_t locked = xkb_state_serialize_mods(xkbState_, XKB_STATE_MODS_LOCKED);
        uint32_t group = xkb_state_serialize_layout(xkbState_, XKB_STATE_LAYOUT_EFFECTIVE);
        zwp_virtual_keyboard_v1_modifiers(virtualKeyboard_, depressed, latched, locked, group);
    }

    void destroyVirtualInput() {
        if (virtualPointer_) {
            zwlr_virtual_pointer_v1_destroy(virtualPointer_);
            virtualPointer_ = nullptr;
        }
        if (virtualKeyboard_) {
            zwp_virtual_keyboard_v1_destroy(virtualKeyboard_);
            virtualKeyboard_ = nullptr;
        }
        if (xkbState_) {
            xkb_state_unref(xkbState_);
            xkbState_ = nullptr;
        }
        if (xkbKeymap_) {
            xkb_keymap_unref(xkbKeymap_);
            xkbKeymap_ = nullptr;
        }
        if (xkbContext_) {
            xkb_context_unref(xkbContext_);
            xkbContext_ = nullptr;
        }
        keysymMap_.clear();
        keyOwners_.clear();
        memset(buttonOwners_, 0, sizeof(buttonOwners_));
    }

    void initClipboard() {
        dataDevice_ = ext_data_control_manager_v1_get_data_device(dataControlMgr_, seat_);
        if (dataDevice_) {
            ext_data_control_device_v1_add_listener(dataDevice_, &kDataDeviceListener, this);
        }
    }

    void closeClipboardRead() {
        if (clipboardReadFd_ >= 0) {
            close(clipboardReadFd_);
            clipboardReadFd_ = -1;
        }
        clipboardReadGen_ = 0;
        clipboardReadBuf_.clear();
    }

    void invalidatePendingClipboard() {
        pendingClipboard_.invalidate();
        closeClipboardRead();
    }

    void destroyClipboard() {
        invalidatePendingClipboard();
        for (auto *holder : activeSources_) {
            if (holder->source) ext_data_control_source_v1_destroy(holder->source);
            delete holder;
        }
        activeSources_.clear();
        for (auto &kv : pendingOffers_) {
            if (kv.second->offer) ext_data_control_offer_v1_destroy(kv.second->offer);
            delete kv.second;
        }
        pendingOffers_.clear();
        if (currentSelectionOffer_) {
            ext_data_control_offer_v1_destroy(currentSelectionOffer_);
            currentSelectionOffer_ = nullptr;
        }
        if (dataDevice_) {
            ext_data_control_device_v1_destroy(dataDevice_);
            dataDevice_ = nullptr;
        }
    }

    void pollClipboardRead() {
        if (clipboardReadFd_ < 0) return;
        char buf[4096];
        for (;;) {
            ssize_t n = read(clipboardReadFd_, buf, sizeof(buf));
            if (n > 0) {
                if (clipboardReadBuf_.size() + static_cast<size_t>(n) > kClipboardLimit) {
                    closeClipboardRead();
                    return;
                }
                clipboardReadBuf_.append(buf, static_cast<size_t>(n));
            } else if (n == 0) {
                std::string received = std::move(clipboardReadBuf_);
                const uint64_t readGen = clipboardReadGen_;
                closeClipboardRead();
                if (received.size() <= kClipboardLimit && svncValidUTF8(received)) {
                    pendingClipboard_.completeRead(readGen, std::move(received));
                }
                return;
            } else if (errno == EINTR) {
                continue;
            } else if (errno == EAGAIN || errno == EWOULDBLOCK) {
                if (svncMonotonicMillis() > clipboardReadDeadline_) {
                    closeClipboardRead();
                }
                return;
            } else {
                closeClipboardRead();
                return;
            }
        }
    }

    void destroyCursorCaptureSession() {
        if (cursorFrame_) {
            ext_image_copy_capture_frame_v1_destroy(cursorFrame_);
            cursorFrame_ = nullptr;
        }
        cursorFrameInFlight_ = false;
        cursorFrameReady_ = false;
        cursorConstraintsReady_ = false;
        cursorPendingWidth_ = cursorPendingHeight_ = 0;
        cursorTargetWidth_ = cursorTargetHeight_ = cursorTargetFormat_ = 0;
        cursorNeedRealloc_ = true;
        cursorBufferHasFullCopy_ = false;
        cursorPendingFormats_.clear();
        cursorBuf_.destroy();
        if (cursorCaptureSession_) {
            ext_image_copy_capture_session_v1_destroy(cursorCaptureSession_);
            cursorCaptureSession_ = nullptr;
        }
        if (cursorSession_) {
            ext_image_copy_capture_cursor_session_v1_destroy(cursorSession_);
            cursorSession_ = nullptr;
        }
    }

    OutputInfo *findOutputByGlobalName(uint32_t globalName) const {
        if (!globalName) return nullptr;
        for (const auto &out : outputs_) {
            if (out && out->globalName == globalName) return out.get();
        }
        return nullptr;
    }

    OutputInfo *findReconnectedOriginalOutput() const {
        if (!capturedOutputId_.hasReliableIdentity()) return nullptr;
        OutputInfo *matched = nullptr;
        for (const auto &out : outputs_) {
            if (!out || !out->done) continue;
            if (otherOutputsAtDisconnect_.count(out->globalName) != 0) continue;
            if (svncWaylandOutputMatches(capturedOutputId_, out->identity)) {
                if (matched) return nullptr; // Ambiguous match: do not guess which monitor to share.
                matched = out.get();
            }
        }
        return matched;
    }

    void enterOutputDisconnected(uint32_t removedGlobalName) {
        otherOutputsAtDisconnect_.clear();
        for (const auto &out : outputs_) {
            if (out && out->globalName != removedGlobalName) {
                otherOutputsAtDisconnect_.insert(out->globalName);
            }
        }
        destroyCaptureSession();
        captureState_ = CaptureState::OutputDisconnected;
        stoppedOutputName_ = 0;
        fprintf(stderr, "wayland.output: shared output disconnected; waiting for original output to reconnect\n");
    }

    bool startCaptureOnOutput(const OutputInfo &out) {
        destroyCaptureSession();
        activeOutputName_ = out.globalName;
        capturedOutputId_ = out.identity;
        otherOutputsAtDisconnect_.clear();
        stoppedOutputName_ = 0;
        noSupportedShmFormat_ = false;
        captureSource_ = ext_output_image_capture_source_manager_v1_create_source(captureSourceMgr_, out.output);
        if (!captureSource_) return false;

        // Try separate cursor capture if pointer capability is present and supported;
        // otherwise paint cursors directly onto captured frames.
        bool separateCursor = (pointer_ != nullptr) && !cursorSessionUnsupported_;
        uint32_t options = separateCursor
            ? 0u
            : static_cast<uint32_t>(EXT_IMAGE_COPY_CAPTURE_MANAGER_V1_OPTIONS_PAINT_CURSORS);
        captureSession_ = ext_image_copy_capture_manager_v1_create_session(captureMgr_, captureSource_, options);
        if (!captureSession_) {
            destroyCaptureSession();
            return false;
        }
        ext_image_copy_capture_session_v1_add_listener(captureSession_, &kCaptureSessionListener, this);

        if (separateCursor) {
            cursorSession_ = ext_image_copy_capture_manager_v1_create_pointer_cursor_session(
                captureMgr_, captureSource_, pointer_);
            if (cursorSession_) {
                ext_image_copy_capture_cursor_session_v1_add_listener(cursorSession_, &kCursorSessionListener, this);
                cursorCaptureSession_ = ext_image_copy_capture_cursor_session_v1_get_capture_session(cursorSession_);
                if (cursorCaptureSession_) {
                    ext_image_copy_capture_session_v1_add_listener(cursorCaptureSession_,
                                                                   &kCursorCaptureSessionListener, this);
                }
            }
        }

        // Bind virtual pointer to the captured output so absolute coordinates match 1:1.
        if (!viewOnly_ && virtualPointerMgr_ && seat_) {
            if (virtualPointer_) {
                zwlr_virtual_pointer_v1_destroy(virtualPointer_);
                virtualPointer_ = nullptr;
            }
            if (virtualPointerMgrVersion_ >= 2) {
                virtualPointer_ = zwlr_virtual_pointer_manager_v1_create_virtual_pointer_with_output(
                    virtualPointerMgr_, seat_, out.output);
            } else {
                virtualPointer_ = zwlr_virtual_pointer_manager_v1_create_virtual_pointer(virtualPointerMgr_, seat_);
            }
        }
        captureState_ = CaptureState::Active;
        wl_display_flush(display_);
        return true;
    }

    void destroyCaptureSession() {
        destroyCursorCaptureSession();

        if (captureFrame_) {
            ext_image_copy_capture_frame_v1_destroy(captureFrame_);
            captureFrame_ = nullptr;
        }
        frameInFlight_ = false;
        frameReady_ = false;
        captureReady_ = false;
        captureStopped_ = false;
        bufferHasFullCopy_ = false;
        needReallocBuffer_ = true;
        pendingWidth_ = pendingHeight_ = 0;
        targetWidth_ = targetHeight_ = targetShmFormat_ = 0;
        frameTransform_ = kSvncTransformNormal;
        pendingFormats_.clear();
        frameDamages_.clear();
        frameBuf_.destroy();
        if (captureSession_) {
            ext_image_copy_capture_session_v1_destroy(captureSession_);
            captureSession_ = nullptr;
        }
        if (captureSource_) {
            ext_image_capture_source_v1_destroy(captureSource_);
            captureSource_ = nullptr;
        }
        activeOutputName_ = 0;
    }

    bool submitCaptureFrame() {
        if (!captureSession_ || !captureReady_ || frameInFlight_ || captureStopped_) return false;
        if (needReallocBuffer_ || frameBuf_.width != targetWidth_ || frameBuf_.height != targetHeight_ ||
            frameBuf_.format != targetShmFormat_) {
            if (!frameBuf_.allocate(shm_, targetWidth_, targetHeight_, targetShmFormat_)) {
                return false;
            }
            needReallocBuffer_ = false;
            bufferHasFullCopy_ = false;
        }
        captureFrame_ = ext_image_copy_capture_session_v1_create_frame(captureSession_);
        if (!captureFrame_) return false;
        ext_image_copy_capture_frame_v1_add_listener(captureFrame_, &kCaptureFrameListener, this);
        ext_image_copy_capture_frame_v1_attach_buffer(captureFrame_, frameBuf_.buffer);
        if (!bufferHasFullCopy_) {
            ext_image_copy_capture_frame_v1_damage_buffer(captureFrame_, 0, 0,
                                                          static_cast<int32_t>(frameBuf_.width),
                                                          static_cast<int32_t>(frameBuf_.height));
        }
        frameDamages_.clear();
        frameInFlight_ = true;
        ext_image_copy_capture_frame_v1_capture(captureFrame_);
        wl_display_flush(display_);
        return true;
    }

    bool submitCursorFrame() {
        if (!cursorCaptureSession_ || !cursorConstraintsReady_ || cursorFrameInFlight_) return false;
        if (!cursorTargetWidth_ || !cursorTargetHeight_ ||
            cursorTargetWidth_ > kSvncMaxCursorDimension || cursorTargetHeight_ > kSvncMaxCursorDimension)
            return false;
        if (cursorNeedRealloc_ || cursorBuf_.width != cursorTargetWidth_ ||
            cursorBuf_.height != cursorTargetHeight_ || cursorBuf_.format != cursorTargetFormat_) {
            if (!cursorBuf_.allocate(shm_, cursorTargetWidth_, cursorTargetHeight_, cursorTargetFormat_)) {
                return false;
            }
            cursorNeedRealloc_ = false;
            cursorBufferHasFullCopy_ = false;
        }
        cursorFrame_ = ext_image_copy_capture_session_v1_create_frame(cursorCaptureSession_);
        if (!cursorFrame_) return false;
        ext_image_copy_capture_frame_v1_add_listener(cursorFrame_, &kCursorFrameListener, this);
        ext_image_copy_capture_frame_v1_attach_buffer(cursorFrame_, cursorBuf_.buffer);
        if (!cursorBufferHasFullCopy_) {
            ext_image_copy_capture_frame_v1_damage_buffer(cursorFrame_, 0, 0,
                                                          static_cast<int32_t>(cursorBuf_.width),
                                                          static_cast<int32_t>(cursorBuf_.height));
        }
        cursorFrameInFlight_ = true;
        ext_image_copy_capture_frame_v1_capture(cursorFrame_);
        wl_display_flush(display_);
        return true;
    }

    bool waitForInitialFrame(uint64_t timeoutMs) {
        const uint64_t deadline = svncMonotonicMillis() + timeoutMs;
        int wlFd = wl_display_get_fd(display_);
        while (svncMonotonicMillis() < deadline) {
            if (captureStopped_ || noSupportedShmFormat_) return false;
            if (captureReady_ && !frameInFlight_ && !frameReady_) {
                if (!submitCaptureFrame()) return false;
            }
            if (frameReady_) return true;

            while (wl_display_prepare_read(display_) != 0) {
                if (wl_display_dispatch_pending(display_) < 0) return false;
            }
            if (wl_display_flush(display_) < 0 && errno != EAGAIN) {
                wl_display_cancel_read(display_);
                return false;
            }
            uint64_t now = svncMonotonicMillis();
            if (now >= deadline) {
                wl_display_cancel_read(display_);
                return false;
            }
            struct pollfd pfd{wlFd, POLLIN, 0};
            int rc = poll(&pfd, 1, static_cast<int>(std::min<uint64_t>(deadline - now, 50)));
            if (rc > 0) {
                if (wl_display_read_events(display_) < 0) return false;
                if (wl_display_dispatch_pending(display_) < 0) return false;
            } else {
                wl_display_cancel_read(display_);
                if (rc < 0 && errno != EINTR) return false;
            }
        }
        return frameReady_;
    }

    bool pumpWaylandNonBlocking() {
        if (!display_) return false;
        if (wl_display_dispatch_pending(display_) < 0) return false;
        if (wl_display_flush(display_) < 0 && errno != EAGAIN) return false;
        while (wl_display_prepare_read(display_) != 0) {
            if (wl_display_dispatch_pending(display_) < 0) return false;
        }
        struct pollfd pfd{wl_display_get_fd(display_), POLLIN, 0};
        int rc = poll(&pfd, 1, 0);
        if (rc > 0 && (pfd.revents & (POLLIN | POLLERR | POLLHUP))) {
            if (wl_display_read_events(display_) < 0) return false;
            if (wl_display_dispatch_pending(display_) < 0) return false;
        } else {
            wl_display_cancel_read(display_);
        }
        return wl_display_get_error(display_) == 0;
    }

    void applyReadyFrame(rfbScreenInfoPtr screen, std::vector<char> &pixels) {
        if (!frameReady_ || !frameBuf_.data || !frameBuf_.width || !frameBuf_.height) return;
        int w = 0, h = 0;
        svncTransformedDimensions(frameBuf_.width, frameBuf_.height, frameTransform_, w, h);
        const bool resized = (w != screen->width || h != screen->height);
        if (resized) {
            svncResizeFramebuffer(screen, pixels, w, h);
        }
        const bool swapRB = isRedBlueSwapped(frameBuf_.format);
        const uint8_t *src = static_cast<const uint8_t *>(frameBuf_.data);
        if (frameTransform_ != kSvncTransformNormal || resized || frameDamages_.empty()) {
            svncUntransformToBGRX(pixels.data(), w, h, src,
                                  frameBuf_.width, frameBuf_.height, frameBuf_.stride,
                                  frameTransform_, swapRB);
            rfbMarkRectAsModified(screen, 0, 0, w, h);
        } else {
            for (const Rect &r : frameDamages_) {
                int x1 = std::clamp(r.x, 0, w);
                int y1 = std::clamp(r.y, 0, h);
                int x2 = std::clamp(r.x + r.w, 0, w);
                int y2 = std::clamp(r.y + r.h, 0, h);
                if (x2 <= x1 || y2 <= y1) continue;
                for (int y = y1; y < y2; ++y) {
                    svncCopyRowToBGRX(pixels.data() + (static_cast<size_t>(y) * w + x1) * 4,
                                      src + static_cast<size_t>(y) * frameBuf_.stride + static_cast<size_t>(x1) * 4,
                                      x2 - x1, swapRB);
                }
                rfbMarkRectAsModified(screen, x1, y1, x2, y2);
            }
        }
        frameReady_ = false;
        frameDamages_.clear();
    }

    void applyCursorUpdates(rfbScreenInfoPtr screen) {
        if (cursorPosDirty_) {
            cursorPosDirty_ = false;
            svncUpdateCursorPosition(screen, cursorX_, cursorY_);
        }
        if (cursorFrameReady_ && cursorBuf_.data && cursorBuf_.width && cursorBuf_.height &&
            cursorBuf_.width <= kSvncMaxCursorDimension && cursorBuf_.height <= kSvncMaxCursorDimension) {
            cursorFrameReady_ = false;
            const bool swapRB = isRedBlueSwapped(cursorBuf_.format);
            const bool hasAlpha = (cursorBuf_.format == WL_SHM_FORMAT_ARGB8888 ||
                                   cursorBuf_.format == WL_SHM_FORMAT_ABGR8888);
            svncSetCursorFromBytes(screen, static_cast<const uint8_t *>(cursorBuf_.data),
                                   cursorBuf_.width, cursorBuf_.height,
                                   cursorHotX_, cursorHotY_, swapRB, hasAlpha);
        }
    }

    // ---- Wayland Listeners ----

    static void onRegistryGlobal(void *data, wl_registry *reg, uint32_t name,
                                 const char *iface, uint32_t version) {
        auto *self = static_cast<WaylandBackend *>(data);
        if (!strcmp(iface, wl_shm_interface.name)) {
            self->shm_ = static_cast<wl_shm *>(wl_registry_bind(reg, name, &wl_shm_interface, 1));
        } else if (!strcmp(iface, wl_seat_interface.name) && !self->seat_) {
            uint32_t v = std::min(version, 5u);
            self->seat_ = static_cast<wl_seat *>(wl_registry_bind(reg, name, &wl_seat_interface, v));
            wl_seat_add_listener(self->seat_, &kSeatListener, self);
        } else if (!strcmp(iface, wl_output_interface.name)) {
            uint32_t v = std::min(version, 4u);
            wl_output *out = static_cast<wl_output *>(wl_registry_bind(reg, name, &wl_output_interface, v));
            auto info = std::make_unique<OutputInfo>();
            info->backend = self;
            info->globalName = name;
            info->output = out;
            info->done = (v < 2);
            wl_output_add_listener(out, &kOutputListener, info.get());
            self->outputs_.push_back(std::move(info));
        } else if (!strcmp(iface, ext_output_image_capture_source_manager_v1_interface.name)) {
            self->captureSourceMgr_ = static_cast<ext_output_image_capture_source_manager_v1 *>(
                wl_registry_bind(reg, name, &ext_output_image_capture_source_manager_v1_interface, 1));
        } else if (!strcmp(iface, ext_image_copy_capture_manager_v1_interface.name)) {
            self->captureMgr_ = static_cast<ext_image_copy_capture_manager_v1 *>(
                wl_registry_bind(reg, name, &ext_image_copy_capture_manager_v1_interface, 1));
        } else if (!strcmp(iface, zwp_virtual_keyboard_manager_v1_interface.name)) {
            self->virtualKeyboardMgr_ = static_cast<zwp_virtual_keyboard_manager_v1 *>(
                wl_registry_bind(reg, name, &zwp_virtual_keyboard_manager_v1_interface, 1));
        } else if (!strcmp(iface, zwlr_virtual_pointer_manager_v1_interface.name)) {
            self->virtualPointerMgrVersion_ = std::min(version, 2u);
            self->virtualPointerMgr_ = static_cast<zwlr_virtual_pointer_manager_v1 *>(
                wl_registry_bind(reg, name, &zwlr_virtual_pointer_manager_v1_interface,
                                 self->virtualPointerMgrVersion_));
        } else if (!strcmp(iface, ext_data_control_manager_v1_interface.name)) {
            self->dataControlMgr_ = static_cast<ext_data_control_manager_v1 *>(
                wl_registry_bind(reg, name, &ext_data_control_manager_v1_interface, 1));
        }
    }

    static void onRegistryGlobalRemove(void *data, wl_registry *, uint32_t name) {
        auto *self = static_cast<WaylandBackend *>(data);
        for (auto it = self->outputs_.begin(); it != self->outputs_.end(); ++it) {
            if (*it && (*it)->globalName == name) {
                const bool wasActive = (self->activeOutputName_ == name);
                const bool wasJustStopped =
                    (self->captureState_ == CaptureState::StoppedByUser && self->stoppedOutputName_ == name);
                if ((*it)->output) wl_output_destroy((*it)->output);
                self->outputs_.erase(it);
                self->otherOutputsAtDisconnect_.erase(name);
                if (wasActive || wasJustStopped) {
                    self->enterOutputDisconnected(name);
                }
                break;
            }
        }
    }

    static void onOutputGeometry(void *data, wl_output *, int32_t, int32_t, int32_t, int32_t, int32_t,
                                 const char *make, const char *model, int32_t) {
        auto *info = static_cast<OutputInfo *>(data);
        if (make) info->identity.make = make;
        if (model) info->identity.model = model;
    }
    static void onOutputMode(void *, wl_output *, uint32_t, int32_t, int32_t, int32_t) {}
    static void onOutputDone(void *data, wl_output *) {
        auto *info = static_cast<OutputInfo *>(data);
        info->done = true;
        if (info->backend && info->backend->activeOutputName_ == info->globalName) {
            info->backend->capturedOutputId_ = info->identity;
        }
    }
    static void onOutputScale(void *, wl_output *, int32_t) {}
    static void onOutputName(void *data, wl_output *, const char *name) {
        auto *info = static_cast<OutputInfo *>(data);
        if (name) info->identity.name = name;
    }
    static void onOutputDescription(void *data, wl_output *, const char *description) {
        auto *info = static_cast<OutputInfo *>(data);
        if (description) info->identity.description = description;
    }

    static void onSeatCapabilities(void *data, wl_seat *seat, uint32_t caps) {
        auto *self = static_cast<WaylandBackend *>(data);
        if ((caps & WL_SEAT_CAPABILITY_POINTER) && !self->pointer_) {
            self->pointer_ = wl_seat_get_pointer(seat);
            wl_pointer_add_listener(self->pointer_, &pointerListener(), self);
        } else if (!(caps & WL_SEAT_CAPABILITY_POINTER) && self->pointer_) {
            self->destroyCursorCaptureSession();
            wl_pointer_destroy(self->pointer_);
            self->pointer_ = nullptr;
        }
    }

    static void onSeatName(void *, wl_seat *, const char *) {}

    // No-op wl_pointer listener (required whenever wl_pointer is bound)
    static void onPtrEnter(void *, wl_pointer *, uint32_t, wl_surface *, wl_fixed_t, wl_fixed_t) {}
    static void onPtrLeave(void *, wl_pointer *, uint32_t, wl_surface *) {}
    static void onPtrMotion(void *, wl_pointer *, uint32_t, wl_fixed_t, wl_fixed_t) {}
    static void onPtrButton(void *, wl_pointer *, uint32_t, uint32_t, uint32_t, uint32_t) {}
    static void onPtrAxis(void *, wl_pointer *, uint32_t, uint32_t, wl_fixed_t) {}
    static void onPtrFrame(void *, wl_pointer *) {}
    static void onPtrAxisSource(void *, wl_pointer *, uint32_t) {}
    static void onPtrAxisStop(void *, wl_pointer *, uint32_t, uint32_t) {}
    static void onPtrAxisDiscrete(void *, wl_pointer *, uint32_t, int32_t) {}

    // Main capture session listener
    static void onCaptureBufferSize(void *data, ext_image_copy_capture_session_v1 *, uint32_t w, uint32_t h) {
        auto *self = static_cast<WaylandBackend *>(data);
        self->pendingWidth_ = w;
        self->pendingHeight_ = h;
    }
    static void onCaptureShmFormat(void *data, ext_image_copy_capture_session_v1 *, uint32_t fmt) {
        auto *self = static_cast<WaylandBackend *>(data);
        if (self->pendingFormats_.size() < 64) self->pendingFormats_.push_back(fmt);
    }
    static void onCaptureDmabufDevice(void *, ext_image_copy_capture_session_v1 *, wl_array *) {}
    static void onCaptureDmabufFormat(void *, ext_image_copy_capture_session_v1 *, uint32_t, wl_array *) {}
    static void onCaptureDone(void *data, ext_image_copy_capture_session_v1 *) {
        auto *self = static_cast<WaylandBackend *>(data);
        uint32_t chosen = 0;
        if (self->pendingWidth_ && self->pendingHeight_ &&
            pickSupportedShmFormat(self->pendingFormats_, chosen)) {
            if (self->targetWidth_ != self->pendingWidth_ ||
                self->targetHeight_ != self->pendingHeight_ ||
                self->targetShmFormat_ != chosen) {
                self->targetWidth_ = self->pendingWidth_;
                self->targetHeight_ = self->pendingHeight_;
                self->targetShmFormat_ = chosen;
                self->needReallocBuffer_ = true;
            }
            self->captureReady_ = true;
            self->noSupportedShmFormat_ = false;
        } else if (!self->captureReady_) {
            self->noSupportedShmFormat_ = true;
        }
        self->pendingFormats_.clear();
    }
    static void onCaptureStopped(void *data, ext_image_copy_capture_session_v1 *) {
        auto *self = static_cast<WaylandBackend *>(data);
        self->captureStopped_ = true;
        self->captureReady_ = false;
        self->stoppedOutputName_ = self->activeOutputName_;
        if (self->captureState_ == CaptureState::Active) {
            if (!self->findOutputByGlobalName(self->activeOutputName_)) {
                self->enterOutputDisconnected(self->activeOutputName_);
            } else {
                // Per ext-image-copy-capture-v1, stopped may indicate the user ended capture;
                // do not automatically recreate the session unless global_remove proves output unplug.
                self->captureState_ = CaptureState::StoppedByUser;
                fprintf(stderr, "wayland.capture: session stopped by compositor; capture halted\n");
            }
        }
    }

    // Main capture frame listener
    static void onFrameTransform(void *data, ext_image_copy_capture_frame_v1 *, uint32_t transform) {
        static_cast<WaylandBackend *>(data)->frameTransform_ = transform;
    }
    static void onFrameDamage(void *data, ext_image_copy_capture_frame_v1 *,
                              int32_t x, int32_t y, int32_t w, int32_t h) {
        auto *self = static_cast<WaylandBackend *>(data);
        if (w > 0 && h > 0) self->frameDamages_.push_back(Rect{x, y, w, h});
    }
    static void onFramePresentationTime(void *, ext_image_copy_capture_frame_v1 *, uint32_t, uint32_t, uint32_t) {}
    static void onFrameReady(void *data, ext_image_copy_capture_frame_v1 *frame) {
        auto *self = static_cast<WaylandBackend *>(data);
        ext_image_copy_capture_frame_v1_destroy(frame);
        if (self->captureFrame_ == frame) self->captureFrame_ = nullptr;
        self->frameInFlight_ = false;
        self->bufferHasFullCopy_ = true;
        self->frameReady_ = true;
    }
    static void onFrameFailed(void *data, ext_image_copy_capture_frame_v1 *frame, uint32_t reason) {
        auto *self = static_cast<WaylandBackend *>(data);
        ext_image_copy_capture_frame_v1_destroy(frame);
        if (self->captureFrame_ == frame) self->captureFrame_ = nullptr;
        self->frameInFlight_ = false;
        self->frameDamages_.clear();
        if (reason == EXT_IMAGE_COPY_CAPTURE_FRAME_V1_FAILURE_REASON_BUFFER_CONSTRAINTS) {
            self->needReallocBuffer_ = true;
        } else if (reason == EXT_IMAGE_COPY_CAPTURE_FRAME_V1_FAILURE_REASON_STOPPED) {
            self->captureStopped_ = true;
            self->captureReady_ = false;
            self->stoppedOutputName_ = self->activeOutputName_;
            if (self->captureState_ == CaptureState::Active) {
                if (!self->findOutputByGlobalName(self->activeOutputName_)) {
                    self->enterOutputDisconnected(self->activeOutputName_);
                } else {
                    self->captureState_ = CaptureState::StoppedByUser;
                }
            }
        }
    }

    // Cursor session listener
    static void onCursorEnter(void *data, ext_image_copy_capture_cursor_session_v1 *) {
        static_cast<WaylandBackend *>(data)->cursorInside_ = true;
    }
    static void onCursorLeave(void *data, ext_image_copy_capture_cursor_session_v1 *) {
        static_cast<WaylandBackend *>(data)->cursorInside_ = false;
    }
    static void onCursorPosition(void *data, ext_image_copy_capture_cursor_session_v1 *, int32_t x, int32_t y) {
        auto *self = static_cast<WaylandBackend *>(data);
        self->cursorX_ = x;
        self->cursorY_ = y;
        self->cursorPosDirty_ = true;
    }
    static void onCursorHotspot(void *data, ext_image_copy_capture_cursor_session_v1 *, int32_t x, int32_t y) {
        auto *self = static_cast<WaylandBackend *>(data);
        self->cursorPendingHotX_ = x;
        self->cursorPendingHotY_ = y;
    }

    // Cursor capture session listener
    static void onCursorBufferSize(void *data, ext_image_copy_capture_session_v1 *, uint32_t w, uint32_t h) {
        auto *self = static_cast<WaylandBackend *>(data);
        self->cursorPendingWidth_ = w;
        self->cursorPendingHeight_ = h;
    }
    static void onCursorShmFormat(void *data, ext_image_copy_capture_session_v1 *, uint32_t fmt) {
        auto *self = static_cast<WaylandBackend *>(data);
        if (self->cursorPendingFormats_.size() < 64) self->cursorPendingFormats_.push_back(fmt);
    }
    static void onCursorDone(void *data, ext_image_copy_capture_session_v1 *) {
        auto *self = static_cast<WaylandBackend *>(data);
        uint32_t chosen = 0;
        if (self->cursorPendingWidth_ && self->cursorPendingHeight_ &&
            pickCursorShmFormat(self->cursorPendingFormats_, chosen)) {
            if (self->cursorTargetWidth_ != self->cursorPendingWidth_ ||
                self->cursorTargetHeight_ != self->cursorPendingHeight_ ||
                self->cursorTargetFormat_ != chosen) {
                self->cursorTargetWidth_ = self->cursorPendingWidth_;
                self->cursorTargetHeight_ = self->cursorPendingHeight_;
                self->cursorTargetFormat_ = chosen;
                self->cursorNeedRealloc_ = true;
            }
            self->cursorConstraintsReady_ = true;
        }
        self->cursorPendingFormats_.clear();
    }
    static void onCursorStopped(void *data, ext_image_copy_capture_session_v1 *) {
        auto *self = static_cast<WaylandBackend *>(data);
        self->cursorConstraintsReady_ = false;
        if (!self->captureStopped_ && !self->cursorSessionUnsupported_) {
            fprintf(stderr, "wayland.cursor: cursor capture stopped; falling back to composited cursor\n");
            self->cursorSessionUnsupported_ = true;
            self->needFallbackPaintCursors_ = true;
        }
    }

    // Cursor capture frame listener
    static void onCursorFrameTransform(void *, ext_image_copy_capture_frame_v1 *, uint32_t) {}
    static void onCursorFrameDamage(void *, ext_image_copy_capture_frame_v1 *, int32_t, int32_t, int32_t, int32_t) {}
    static void onCursorFrameReady(void *data, ext_image_copy_capture_frame_v1 *frame) {
        auto *self = static_cast<WaylandBackend *>(data);
        ext_image_copy_capture_frame_v1_destroy(frame);
        if (self->cursorFrame_ == frame) self->cursorFrame_ = nullptr;
        self->cursorFrameInFlight_ = false;
        self->cursorBufferHasFullCopy_ = true;
        self->cursorHotX_ = self->cursorPendingHotX_;
        self->cursorHotY_ = self->cursorPendingHotY_;
        self->cursorFrameReady_ = true;
    }
    static void onCursorFrameFailed(void *data, ext_image_copy_capture_frame_v1 *frame, uint32_t reason) {
        auto *self = static_cast<WaylandBackend *>(data);
        ext_image_copy_capture_frame_v1_destroy(frame);
        if (self->cursorFrame_ == frame) self->cursorFrame_ = nullptr;
        self->cursorFrameInFlight_ = false;
        if (reason == EXT_IMAGE_COPY_CAPTURE_FRAME_V1_FAILURE_REASON_BUFFER_CONSTRAINTS) {
            self->cursorNeedRealloc_ = true;
        }
    }

    // Clipboard data control listeners
    static void onDataOffer(void *data, ext_data_control_device_v1 *, ext_data_control_offer_v1 *offer) {
        auto *self = static_cast<WaylandBackend *>(data);
        auto *info = new OfferInfo{self, offer, {}};
        self->pendingOffers_[offer] = info;
        ext_data_control_offer_v1_add_listener(offer, &kDataOfferListener, info);
    }
    static void onOfferMime(void *data, ext_data_control_offer_v1 *, const char *mime) {
        auto *info = static_cast<OfferInfo *>(data);
        if (mime && info->mimes.size() < 128) info->mimes.emplace_back(mime);
    }
    static void onSelection(void *data, ext_data_control_device_v1 *, ext_data_control_offer_v1 *offer) {
        auto *self = static_cast<WaylandBackend *>(data);
        // Always invalidate any unsent pending clipboard text and in-flight read
        // before early returns (e.g. cleared clipboard, non-text MIME, or own selection).
        self->invalidatePendingClipboard();
        if (self->currentSelectionOffer_) {
            ext_data_control_offer_v1_destroy(self->currentSelectionOffer_);
            self->currentSelectionOffer_ = nullptr;
        }
        if (!offer) return;
        auto it = self->pendingOffers_.find(offer);
        if (it == self->pendingOffers_.end()) {
            ext_data_control_offer_v1_destroy(offer);
            return;
        }
        std::unique_ptr<OfferInfo> info(it->second);
        self->pendingOffers_.erase(it);
        self->currentSelectionOffer_ = offer;

        // Ignore our own selection echo.
        for (const auto &m : info->mimes) {
            if (m == kClipboardSentinelMime) return;
        }
        const char *preferred[] = {"text/plain;charset=utf-8", "UTF8_STRING", "text/plain"};
        const char *chosen = nullptr;
        for (const char *p : preferred) {
            if (std::find(info->mimes.begin(), info->mimes.end(), p) != info->mimes.end()) {
                chosen = p;
                break;
            }
        }
        if (!chosen) return;
        int fds[2];
        if (pipe2(fds, O_CLOEXEC | O_NONBLOCK) != 0) return;
        const uint64_t readGen = self->pendingClipboard_.beginRead();
        ext_data_control_offer_v1_receive(offer, chosen, fds[1]);
        close(fds[1]);
        wl_display_flush(self->display_);
        self->clipboardReadFd_ = fds[0];
        self->clipboardReadGen_ = readGen;
        self->clipboardReadDeadline_ = svncMonotonicMillis() + 2000;
        self->clipboardReadBuf_.clear();
    }
    static void onPrimarySelection(void *data, ext_data_control_device_v1 *, ext_data_control_offer_v1 *offer) {
        auto *self = static_cast<WaylandBackend *>(data);
        if (!offer) return;
        auto it = self->pendingOffers_.find(offer);
        if (it != self->pendingOffers_.end()) {
            delete it->second;
            self->pendingOffers_.erase(it);
        }
        ext_data_control_offer_v1_destroy(offer);
    }
    static void onDataDeviceFinished(void *data, ext_data_control_device_v1 *dev) {
        auto *self = static_cast<WaylandBackend *>(data);
        self->invalidatePendingClipboard();
        if (self->dataDevice_ == dev) {
            ext_data_control_device_v1_destroy(dev);
            self->dataDevice_ = nullptr;
        }
    }
    static void onDataSourceSend(void *data, ext_data_control_source_v1 *, const char *, int32_t fd) {
        auto *holder = static_cast<ClipboardSourceHolder *>(data);
        svncWriteAllNonBlocking(fd, holder->text, svncMonotonicMillis, 200);
        close(fd);
    }
    static void onDataSourceCancelled(void *data, ext_data_control_source_v1 *source) {
        auto *holder = static_cast<ClipboardSourceHolder *>(data);
        holder->backend->activeSources_.erase(holder);
        ext_data_control_source_v1_destroy(source);
        delete holder;
    }

    static constexpr wl_registry_listener kRegistryListener = {
        onRegistryGlobal,
        onRegistryGlobalRemove,
    };
    static constexpr wl_output_listener kOutputListener = {
        onOutputGeometry,
        onOutputMode,
        onOutputDone,
        onOutputScale,
        onOutputName,
        onOutputDescription,
    };
    static constexpr wl_seat_listener kSeatListener = {
        onSeatCapabilities,
        onSeatName,
    };
    static const wl_pointer_listener &pointerListener() {
        static const wl_pointer_listener listener = [] {
            wl_pointer_listener l{};
            l.enter = onPtrEnter;
            l.leave = onPtrLeave;
            l.motion = onPtrMotion;
            l.button = onPtrButton;
            l.axis = onPtrAxis;
            l.frame = onPtrFrame;
            l.axis_source = onPtrAxisSource;
            l.axis_stop = onPtrAxisStop;
            l.axis_discrete = onPtrAxisDiscrete;
            return l;
        }();
        return listener;
    }
    static constexpr ext_image_copy_capture_session_v1_listener kCaptureSessionListener = {
        onCaptureBufferSize,
        onCaptureShmFormat,
        onCaptureDmabufDevice,
        onCaptureDmabufFormat,
        onCaptureDone,
        onCaptureStopped,
    };
    static constexpr ext_image_copy_capture_frame_v1_listener kCaptureFrameListener = {
        onFrameTransform,
        onFrameDamage,
        onFramePresentationTime,
        onFrameReady,
        onFrameFailed,
    };
    static constexpr ext_image_copy_capture_cursor_session_v1_listener kCursorSessionListener = {
        onCursorEnter,
        onCursorLeave,
        onCursorPosition,
        onCursorHotspot,
    };
    static constexpr ext_image_copy_capture_session_v1_listener kCursorCaptureSessionListener = {
        onCursorBufferSize,
        onCursorShmFormat,
        onCaptureDmabufDevice,
        onCaptureDmabufFormat,
        onCursorDone,
        onCursorStopped,
    };
    static constexpr ext_image_copy_capture_frame_v1_listener kCursorFrameListener = {
        onCursorFrameTransform,
        onCursorFrameDamage,
        onFramePresentationTime,
        onCursorFrameReady,
        onCursorFrameFailed,
    };
    static constexpr ext_data_control_device_v1_listener kDataDeviceListener = {
        onDataOffer,
        onSelection,
        onDataDeviceFinished,
        onPrimarySelection,
    };
    static constexpr ext_data_control_offer_v1_listener kDataOfferListener = {
        onOfferMime,
    };
    static constexpr ext_data_control_source_v1_listener kDataSourceListener = {
        onDataSourceSend,
        onDataSourceCancelled,
    };

    bool viewOnly_ = false;
    bool initRejectedByUser_ = false;
    wl_display *display_ = nullptr;
    wl_registry *registry_ = nullptr;
    wl_shm *shm_ = nullptr;
    wl_seat *seat_ = nullptr;
    wl_pointer *pointer_ = nullptr;
    std::vector<std::unique_ptr<OutputInfo>> outputs_;

    ext_output_image_capture_source_manager_v1 *captureSourceMgr_ = nullptr;
    ext_image_copy_capture_manager_v1 *captureMgr_ = nullptr;
    zwp_virtual_keyboard_manager_v1 *virtualKeyboardMgr_ = nullptr;
    zwlr_virtual_pointer_manager_v1 *virtualPointerMgr_ = nullptr;
    uint32_t virtualPointerMgrVersion_ = 1;
    ext_data_control_manager_v1 *dataControlMgr_ = nullptr;

    // Main screen capture state
    CaptureState captureState_ = CaptureState::Idle;
    uint32_t activeOutputName_ = 0;
    uint32_t stoppedOutputName_ = 0;
    SvncWaylandOutputIdentity capturedOutputId_;
    std::set<uint32_t> otherOutputsAtDisconnect_;
    bool noSupportedShmFormat_ = false;
    ext_image_capture_source_v1 *captureSource_ = nullptr;
    ext_image_copy_capture_session_v1 *captureSession_ = nullptr;
    ext_image_copy_capture_frame_v1 *captureFrame_ = nullptr;
    uint32_t pendingWidth_ = 0, pendingHeight_ = 0;
    std::vector<uint32_t> pendingFormats_;
    uint32_t targetWidth_ = 0, targetHeight_ = 0, targetShmFormat_ = 0;
    uint32_t frameTransform_ = kSvncTransformNormal;
    bool captureReady_ = false;
    bool captureStopped_ = false;
    bool needReallocBuffer_ = true;
    bool bufferHasFullCopy_ = false;
    bool frameInFlight_ = false;
    bool frameReady_ = false;
    std::vector<Rect> frameDamages_;
    ShmBuffer frameBuf_;

    // Cursor capture state
    ext_image_copy_capture_cursor_session_v1 *cursorSession_ = nullptr;
    ext_image_copy_capture_session_v1 *cursorCaptureSession_ = nullptr;
    ext_image_copy_capture_frame_v1 *cursorFrame_ = nullptr;
    uint32_t cursorPendingWidth_ = 0, cursorPendingHeight_ = 0;
    std::vector<uint32_t> cursorPendingFormats_;
    uint32_t cursorTargetWidth_ = 0, cursorTargetHeight_ = 0, cursorTargetFormat_ = 0;
    bool cursorConstraintsReady_ = false;
    bool cursorNeedRealloc_ = true;
    bool cursorBufferHasFullCopy_ = false;
    bool cursorFrameInFlight_ = false;
    bool cursorFrameReady_ = false;
    bool cursorInside_ = true;
    bool cursorPosDirty_ = false;
    bool cursorSessionUnsupported_ = false;
    bool needFallbackPaintCursors_ = false;
    int cursorX_ = 0, cursorY_ = 0;
    int cursorPendingHotX_ = 0, cursorPendingHotY_ = 0;
    int cursorHotX_ = 0, cursorHotY_ = 0;
    ShmBuffer cursorBuf_;

    // Virtual input state
    zwp_virtual_keyboard_v1 *virtualKeyboard_ = nullptr;
    zwlr_virtual_pointer_v1 *virtualPointer_ = nullptr;
    xkb_context *xkbContext_ = nullptr;
    xkb_keymap *xkbKeymap_ = nullptr;
    xkb_state *xkbState_ = nullptr;
    xkb_keycode_t shiftLeftKeycode_ = 0;
    std::map<xkb_keysym_t, KeyMapping> keysymMap_;
    std::map<xkb_keycode_t, unsigned> keyOwners_;
    unsigned buttonOwners_[3]{};

    // Clipboard state
    ext_data_control_device_v1 *dataDevice_ = nullptr;
    ext_data_control_offer_v1 *currentSelectionOffer_ = nullptr;
    std::map<ext_data_control_offer_v1 *, OfferInfo *> pendingOffers_;
    std::set<ClipboardSourceHolder *> activeSources_;
    int clipboardReadFd_ = -1;
    uint64_t clipboardReadGen_ = 0;
    uint64_t clipboardReadDeadline_ = 0;
    std::string clipboardReadBuf_;
    SvncPendingClipboard pendingClipboard_;
};

} // namespace

bool waylandSupportsDirectCapture(bool viewOnly) {
    struct Probe {
        bool shm = false;
        bool seat = false;
        bool output = false;
        bool sourceMgr = false;
        bool captureMgr = false;
        bool virtualKbd = false;
        bool virtualPtr = false;
    } probe{};

    wl_display *d = wl_display_connect(nullptr);
    if (!d) return false;
    wl_registry *reg = wl_display_get_registry(d);
    if (!reg) {
        wl_display_disconnect(d);
        return false;
    }
    static const wl_registry_listener listener = {
        [](void *data, wl_registry *, uint32_t, const char *iface, uint32_t) {
            auto *p = static_cast<Probe *>(data);
            if (!strcmp(iface, wl_shm_interface.name)) p->shm = true;
            else if (!strcmp(iface, wl_seat_interface.name)) p->seat = true;
            else if (!strcmp(iface, wl_output_interface.name)) p->output = true;
            else if (!strcmp(iface, ext_output_image_capture_source_manager_v1_interface.name)) p->sourceMgr = true;
            else if (!strcmp(iface, ext_image_copy_capture_manager_v1_interface.name)) p->captureMgr = true;
            else if (!strcmp(iface, zwp_virtual_keyboard_manager_v1_interface.name)) p->virtualKbd = true;
            else if (!strcmp(iface, zwlr_virtual_pointer_manager_v1_interface.name)) p->virtualPtr = true;
        },
        [](void *, wl_registry *, uint32_t) {},
    };
    wl_registry_add_listener(reg, &listener, &probe);
    wl_display_roundtrip(d);
    wl_registry_destroy(reg);
    wl_display_disconnect(d);

    if (!probe.shm || !probe.output || !probe.sourceMgr || !probe.captureMgr) return false;
    if (!viewOnly && (!probe.seat || !probe.virtualKbd || !probe.virtualPtr)) return false;
    return true;
}

std::unique_ptr<DesktopBackend> createWaylandBackend() {
    return std::make_unique<WaylandBackend>();
}
