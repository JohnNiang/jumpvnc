// SPDX-License-Identifier: GPL-2.0-or-later
// Wayland desktop adapter via xdg-desktop-portal (RemoteDesktop, ScreenCast, Clipboard)
// and PipeWire, supporting GNOME (Mutter) and KDE Plasma 6 (KWin).
#include "backend.h"
#include "wayland_helpers.h"

#include <linux/input-event-codes.h>
#include <pipewire/pipewire.h>
#include <spa/buffer/meta.h>
#include <spa/param/video/format-utils.h>
#include <spa/pod/builder.h>
#include <systemd/sd-bus.h>

#include <algorithm>
#include <atomic>
#include <cerrno>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <map>
#include <mutex>
#include <poll.h>
#include <set>
#include <string>
#include <sys/mman.h>
#include <unistd.h>
#include <vector>

namespace {

constexpr const char *kPortalBusName = "org.freedesktop.portal.Desktop";
constexpr const char *kPortalObjectPath = "/org/freedesktop/portal/desktop";
constexpr const char *kRemoteDesktopIface = "org.freedesktop.portal.RemoteDesktop";
constexpr const char *kScreenCastIface = "org.freedesktop.portal.ScreenCast";
constexpr const char *kClipboardIface = "org.freedesktop.portal.Clipboard";
constexpr const char *kRequestIface = "org.freedesktop.portal.Request";
constexpr const char *kSessionIface = "org.freedesktop.portal.Session";
constexpr const char *kScreenSaverBus = "org.freedesktop.ScreenSaver";
constexpr const char *kScreenSaverIface = "org.freedesktop.ScreenSaver";
constexpr const char *kGnomeScreenSaverBus = "org.gnome.ScreenSaver";
constexpr const char *kGnomeScreenSaverIface = "org.gnome.ScreenSaver";

static_assert(kSvncSpaChunkFlagCorrupted == SPA_CHUNK_FLAG_CORRUPTED,
              "kSvncSpaChunkFlagCorrupted must match SPA_CHUNK_FLAG_CORRUPTED");

constexpr uint32_t kDeviceKeyboard = 1u;
constexpr uint32_t kDevicePointer = 2u;
constexpr uint32_t kSourceMonitor = 1u;
constexpr uint32_t kCursorHidden = 1u;
constexpr uint32_t kCursorEmbedded = 2u;
constexpr uint32_t kCursorMetadata = 4u;
constexpr uint32_t kPersistExplicitlyRevoked = 2u;

constexpr int kDefaultPlaceholderWidth = 1280;
constexpr int kDefaultPlaceholderHeight = 720;

struct Rect {
    int x = 0, y = 0, w = 0, h = 0;
};

struct CursorSnapshot {
    bool posDirty = false;
    int x = 0, y = 0;
    bool shapeDirty = false;
    uint32_t width = 0, height = 0;
    int hotX = 0, hotY = 0;
    uint32_t format = SPA_VIDEO_FORMAT_UNKNOWN;
    std::vector<uint8_t> pixels;
};

bool isSupportedPortalFormat(uint32_t fmt) {
    return fmt == SPA_VIDEO_FORMAT_BGRx || fmt == SPA_VIDEO_FORMAT_BGRA ||
           fmt == SPA_VIDEO_FORMAT_RGBx || fmt == SPA_VIDEO_FORMAT_RGBA;
}

bool isPortalPixelSwapRB(uint32_t fmt) {
    return fmt == SPA_VIDEO_FORMAT_RGBx || fmt == SPA_VIDEO_FORMAT_RGBA;
}

rfbKeySym asciiToggleCaseKeysym(rfbKeySym sym) {
    if (sym >= 'a' && sym <= 'z') return sym - ('a' - 'A');
    if (sym >= 'A' && sym <= 'Z') return sym + ('a' - 'A');
    return 0;
}

class PortalBackend final : public DesktopBackend {
public:
    explicit PortalBackend(std::string stateDir) : stateDir_(std::move(stateDir)) {
        const char *overridePath = getenv("SVNC_PORTAL_TOKEN_FILE");
        if (overridePath && *overridePath) {
            tokenPath_ = overridePath;
        } else if (!stateDir_.empty()) {
            tokenPath_ = stateDir_ + "/portal-restore-token";
        }
    }

    ~PortalBackend() override { shutdown(); }

    const char *desktopName() const override {
        return "JumpVNC Server / LibVNCServer / Linux Wayland Portal";
    }

    const char *unavailableMessage() const override {
        switch (lifecycle_.state) {
        case SvncPortalState::Denied:
            return "capture.unavailable: Wayland desktop sharing authorization denied by user";
        case SvncPortalState::StoppedByUser:
            return "capture.unavailable: Wayland desktop sharing stopped by user";
        case SvncPortalState::SuspendedForLock:
            return "capture.unavailable: Wayland desktop locked; waiting for unlock";
        case SvncPortalState::Failed:
            return "capture.unavailable: Wayland portal session failed";
        default:
            return "capture.unavailable: waiting for Wayland portal authorization or PipeWire stream";
        }
    }

    bool isAvailable() const override {
        std::lock_guard<std::mutex> lock(frameMutex_);
        if (lifecycle_.state != SvncPortalState::Streaming || pwError_.load() || !hasStagedFrame_) {
            return false;
        }
        return pwStreaming_.load() || pwIdlePaused_.load() || isResumingFromIdle();
    }

    bool init(bool viewOnly, int &width, int &height, std::string &error) override {
        viewOnly_ = viewOnly;
        pw_init(nullptr, nullptr);
        pwInitialized_ = true;

        int rc = sd_bus_open_user(&bus_);
        if (rc < 0 || !bus_) {
            error = "Cannot connect to user D-Bus session for xdg-desktop-portal.";
            shutdown();
            return false;
        }
        const char *uniqueName = nullptr;
        if (sd_bus_get_unique_name(bus_, &uniqueName) < 0 || !uniqueName) {
            error = "Cannot determine D-Bus unique name.";
            shutdown();
            return false;
        }
        senderSanitized_ = svncSanitizeDBusSender(uniqueName);

        // Verify xdg-desktop-portal ScreenCast / RemoteDesktop availability.
        if (!getPortalUintProperty(kScreenCastIface, "version", screenCastVer_) || screenCastVer_ == 0) {
            error = "xdg-desktop-portal ScreenCast interface is not available on this desktop.";
            shutdown();
            return false;
        }
        hasRemoteDesktop_ = !viewOnly_ &&
                            getPortalUintProperty(kRemoteDesktopIface, "version", remoteDesktopVer_) &&
                            remoteDesktopVer_ > 0;
        if (!viewOnly_ && !hasRemoteDesktop_) {
            fprintf(stderr, "portal.input: org.freedesktop.portal.RemoteDesktop unavailable; continuing view-only.\n");
        }
        uint32_t clipboardVer = 0;
        hasClipboardPortal_ = hasRemoteDesktop_ &&
                              getPortalUintProperty(kClipboardIface, "version", clipboardVer) &&
                              clipboardVer > 0;

        uint32_t availCursorModes = 0;
        if (getPortalUintProperty(kScreenCastIface, "AvailableCursorModes", availCursorModes)) {
            if (availCursorModes & kCursorMetadata) cursorMode_ = kCursorMetadata;
            else if (availCursorModes & kCursorEmbedded) cursorMode_ = kCursorEmbedded;
            else cursorMode_ = kCursorHidden;
        } else {
            cursorMode_ = kCursorEmbedded;
        }

        subscribeScreenSaverSignals();
        lifecycle_.screenLocked = queryScreenLocked();

        restoreToken_ = svncReadRestoreToken(tokenPath_);
        if (!beginPortalSession()) {
            error = "Failed to initiate xdg-desktop-portal session.";
            shutdown();
            return false;
        }

        // Wait briefly for silent restore-token completion + initial PipeWire frame.
        // If a system permission dialog is waiting for user confirmation, return ready
        // with placeholder geometry so the Go Agent does not time out while the user clicks Allow.
        const uint64_t deadline = svncMonotonicMillis() + 2500;
        while (svncMonotonicMillis() < deadline) {
            if (!pumpDBusNonBlocking()) break;
            if (lifecycle_.state == SvncPortalState::Failed || lifecycle_.state == SvncPortalState::Denied) break;
            if (lifecycle_.state == SvncPortalState::Streaming) {
                std::lock_guard<std::mutex> lock(frameMutex_);
                if (hasStagedFrame_ && stagedWidth_ > 0 && stagedHeight_ > 0) {
                    width = stagedWidth_;
                    height = stagedHeight_;
                    return true;
                }
            }
            int fd = sd_bus_get_fd(bus_);
            int ev = sd_bus_get_events(bus_);
            if (fd < 0 || ev < 0) break;
            struct pollfd pfd{fd, static_cast<short>(ev), 0};
            poll(&pfd, 1, 25);
        }

        if (lifecycle_.state == SvncPortalState::Failed) {
            error = portalError_.empty() ? "xdg-desktop-portal session failed." : portalError_;
            shutdown();
            return false;
        }
        if (lifecycle_.state == SvncPortalState::Denied) {
            fprintf(stderr,
                    "portal.denied: desktop sharing cancelled by user; connect a client to request authorization again\n");
            width = kDefaultPlaceholderWidth;
            height = kDefaultPlaceholderHeight;
            return true;
        }

        fprintf(stderr, "portal.pending: waiting for desktop sharing authorization\n");
        width = kDefaultPlaceholderWidth;
        height = kDefaultPlaceholderHeight;
        return true;
    }

    void populateInitialFrame(std::vector<char> &pixels) override {
        std::lock_guard<std::mutex> lock(frameMutex_);
        if (!hasStagedFrame_ || stagedWidth_ <= 0 || stagedHeight_ <= 0) return;
        const size_t expected = static_cast<size_t>(stagedWidth_) * stagedHeight_ * 4;
        if (pixels.size() != expected || stagedPixels_.size() != expected) return;
        memcpy(pixels.data(), stagedPixels_.data(), expected);
        stagedDirty_ = false;
        stagedDamages_.clear();
    }

    void shutdown() override {
        if (!stashedLockRestoreToken_.empty()) {
            stashedLockRestoreToken_.clear();
            svncRemoveRestoreToken(tokenPath_);
        }
        stopPipeWire();
        invalidatePendingClipboard();
        outboundClipboardText_.clear();
        clearPortalSlots();
        clearScreenSaverSlots();
        closePortalSession();
        if (bus_) {
            sd_bus_flush_close_unref(bus_);
            bus_ = nullptr;
        }
        if (pwInitialized_) {
            pw_deinit();
            pwInitialized_ = false;
        }
    }

    bool processEvents(rfbScreenInfoPtr screen, std::vector<char> &pixels) override {
        if (!bus_) return false;
        if (!pumpDBusNonBlocking()) return false;
        if (lifecycle_.expirePendingStopToken(svncMonotonicMillis())) {
            if (!stashedLockRestoreToken_.empty()) {
                stashedLockRestoreToken_.clear();
                svncRemoveRestoreToken(tokenPath_);
            }
        }
        pollClipboardRead();
        svncBroadcastClipboardIfReady(screen, pendingClipboard_.text, pendingClipboard_.dirty);
        const bool clientsPresent = hasClients_.load() && screen && screen->clientHead != nullptr;
        if (clientsPresent) {
            applyStagedFrame(screen, pixels);
            applyStagedCursor(screen);
        } else if (lifecycle_.state == SvncPortalState::Streaming && hasInitialFrame_.load() &&
                   !pwIdlePaused_.load() && pwStream_) {
            setPipeWireActive(false);
        }
        return true;
    }

    bool capture(rfbScreenInfoPtr screen, std::vector<char> &pixels) override {
        // Process D-Bus events first so Session.Closed or ScreenSaver.ActiveChanged
        // is observed before reacting to any PipeWire error triggered by teardown.
        if (!pumpDBusNonBlocking()) return false;
        if (lifecycle_.state == SvncPortalState::Streaming && pwError_.exchange(false)) {
            stopPipeWire();
            invalidatePendingClipboard();
            outboundClipboardText_.clear();
            clearPortalSlots();
            closePortalSession();
            const bool locked = lifecycle_.screenLocked || queryScreenLocked();
            if (locked) {
                bool stashToken = false;
                lifecycle_.onSessionClosed(true, svncMonotonicMillis(), stashToken);
                fprintf(stderr, "portal.locked: PipeWire stream interrupted while screen locked; waiting for unlock\n");
            } else {
                lifecycle_.onTechnicalFailure(false, false);
                fprintf(stderr, "portal.error: PipeWire stream failed; waiting for next client connection\n");
            }
            return false;
        }
        if (lifecycle_.state != SvncPortalState::Streaming) {
            return false;
        }
        if (pwIdlePaused_.load() && hasClients_.load() && pwStream_) {
            setPipeWireActive(true);
        }
        applyStagedFrame(screen, pixels);
        return isAvailable();
    }

    void pollCursor(rfbScreenInfoPtr screen) override {
        if (!hasClients_.load() || !screen || !screen->clientHead) return;
        applyStagedCursor(screen);
    }

    void onAuthenticatedClientsChanged(unsigned count, bool newClientAuthenticated) override {
        const bool nowHasClients = (count > 0);
        const bool hadClients = hasClients_.exchange(nowHasClients);

        if (!nowHasClients) {
            if (lifecycle_.state == SvncPortalState::Streaming && hasInitialFrame_.load() && pwStream_) {
                setPipeWireActive(false);
            }
            return;
        }

        if (!hadClients && lifecycle_.state == SvncPortalState::Streaming && pwStream_) {
            markNeedFullRefresh();
            setPipeWireActive(true);
        }

        if (newClientAuthenticated && !svncPortalIsPending(lifecycle_.state) &&
            lifecycle_.state != SvncPortalState::Streaming) {
            const bool locked = lifecycle_.screenLocked || queryScreenLocked();
            if (lifecycle_.onNewAuthenticatedClient(locked)) {
                if (!stashedLockRestoreToken_.empty()) {
                    stashedLockRestoreToken_.clear();
                    svncRemoveRestoreToken(tokenPath_);
                }
                fprintf(stderr, "portal.reconnect: requesting desktop sharing authorization for new client\n");
                if (!beginPortalSession()) {
                    failPortal("Failed to initiate xdg-desktop-portal session.");
                }
            }
        }
    }

    bool shouldCloseWaitingClients() override {
        return lifecycle_.takeCloseWaitingClients();
    }

    void releaseKeys(rfbClientPtr cl) override {
        if (!cl->clientData) return;
        auto &state = *static_cast<ClientInput *>(cl->clientData);
        const bool active = canInjectInput();
        for (auto entry : state.keys) {
            rfbKeySym sym = entry.first;
            if (keyOwners_[sym] && --keyOwners_[sym] == 0) {
                if (active) sendPortalKeysym(sym, 0);
                keyOwners_.erase(sym);
            }
        }
        state.keys.clear();
        for (unsigned b = 0; b < 3; ++b) {
            if ((state.buttons & (1u << b)) && buttonOwners_[b] && --buttonOwners_[b] == 0) {
                if (active) sendPortalButton(buttonCode(b), 0);
            }
        }
        state.buttons = 0;
        if (bus_) sd_bus_flush(bus_);
    }

    void sendKey(rfbBool down, rfbKeySym sym, rfbClientPtr cl, bool available) override {
        if (!available || viewOnly_ || cl->viewOnly || !cl->clientData || !canInjectInput() ||
            !(grantedDevices_ & kDeviceKeyboard)) {
            return;
        }
        auto &state = *static_cast<ClientInput *>(cl->clientData);
        auto held = state.keys.find(sym);
        if (!down) {
            if (held == state.keys.end()) {
                if (rfbKeySym toggled = asciiToggleCaseKeysym(sym)) {
                    held = state.keys.find(toggled);
                }
            }
            if (held != state.keys.end()) {
                rfbKeySym pressedSym = held->first;
                state.keys.erase(held);
                if (keyOwners_[pressedSym] && --keyOwners_[pressedSym] == 0) {
                    sendPortalKeysym(pressedSym, 0);
                    keyOwners_.erase(pressedSym);
                }
            }
        } else {
            if (held == state.keys.end()) {
                state.keys[sym] = sym;
                ++keyOwners_[sym];
            }
            sendPortalKeysym(sym, 1);
        }
        sd_bus_flush(bus_);
    }

    void sendPointer(int mask, int x, int y, rfbClientPtr cl, bool available) override {
        if (!available || viewOnly_ || cl->viewOnly || !cl->clientData || !canInjectInput() ||
            !(grantedDevices_ & kDevicePointer) || x < 0 || y < 0 ||
            x >= cl->screen->width || y >= cl->screen->height) {
            return;
        }
        auto &state = *static_cast<ClientInput *>(cl->clientData);
        double lx = 0.0, ly = 0.0;
        svncMapLogicalPointer(x, y, cl->screen->width, cl->screen->height,
                              streamLogicalW_, streamLogicalH_, lx, ly);
        sendPortalMotionAbsolute(lx, ly);

        for (unsigned b = 0; b < 3; ++b) {
            if ((static_cast<unsigned>(mask) ^ state.buttons) & (1u << b)) {
                bool down = (mask & (1u << b)) != 0;
                bool emit = down ? buttonOwners_[b]++ == 0 : (buttonOwners_[b] && --buttonOwners_[b] == 0);
                if (emit) sendPortalButton(buttonCode(b), down ? 1u : 0u);
            }
        }
        for (unsigned b = 3; b < 7; ++b) {
            bool down = (mask & (1u << b)) != 0;
            bool wasDown = (state.buttons & (1u << b)) != 0;
            if (down && !wasDown) {
                uint32_t axis = (b <= 4) ? 0u : 1u;
                int32_t step = (b == 3 || b == 5) ? -1 : 1;
                sendPortalAxisDiscrete(axis, step);
            }
        }
        state.buttons = static_cast<unsigned>(mask) & 127u;
        sd_bus_flush(bus_);
        rfbDefaultPtrAddEvent(mask, x, y, cl);
    }

    void setClipboardText(const std::string &utf8Text) override {
        if (!clipboardEnabled_ || !bus_ || sessionHandle_.empty()) return;
        outboundClipboardText_ = utf8Text;
        invalidatePendingClipboard();

        sd_bus_message *m = nullptr;
        if (sd_bus_message_new_method_call(bus_, &m, kPortalBusName, kPortalObjectPath,
                                           kClipboardIface, "SetSelection") < 0) {
            return;
        }
        bool ok = sd_bus_message_append(m, "o", sessionHandle_.c_str()) >= 0 &&
                  sd_bus_message_open_container(m, 'a', "{sv}") >= 0 &&
                  sd_bus_message_open_container(m, 'e', "sv") >= 0 &&
                  sd_bus_message_append(m, "s", "mime_types") >= 0 &&
                  sd_bus_message_open_container(m, 'v', "as") >= 0 &&
                  sd_bus_message_open_container(m, 'a', "s") >= 0 &&
                  sd_bus_message_append(m, "s", "text/plain;charset=utf-8") >= 0 &&
                  sd_bus_message_append(m, "s", "UTF8_STRING") >= 0 &&
                  sd_bus_message_append(m, "s", "text/plain") >= 0 &&
                  sd_bus_message_close_container(m) >= 0 &&
                  sd_bus_message_close_container(m) >= 0 &&
                  sd_bus_message_close_container(m) >= 0 &&
                  sd_bus_message_close_container(m) >= 0;
        if (ok) {
            sendFireAndForget(m);
            sd_bus_flush(bus_);
        }
        sd_bus_message_unref(m);
    }

private:
    struct PendingClipboardRead {
        PortalBackend *backend = nullptr;
        sd_bus_slot *slot = nullptr;
        std::string session;
        uint64_t generation = 0;
    };

    struct PendingClipboardWrite {
        PortalBackend *backend = nullptr;
        sd_bus_slot *slot = nullptr;
        std::string session;
        uint32_t serial = 0;
        std::string text;
    };

    static uint32_t buttonCode(unsigned b) {
        switch (b) {
        case 0: return BTN_LEFT;
        case 1: return BTN_MIDDLE;
        case 2: return BTN_RIGHT;
        default: return BTN_LEFT;
        }
    }

    bool canInjectInput() const {
        return bus_ && hasRemoteDesktop_ && lifecycle_.state == SvncPortalState::Streaming &&
               !sessionHandle_.empty() && pipewireNodeId_ != 0;
    }

    bool isResumingFromIdle() const {
        const uint64_t deadline = pwResumeDeadlineMs_.load();
        return deadline != 0 && svncMonotonicMillis() < deadline;
    }

    void markNeedFullRefresh() {
        needFullRefreshOnResume_.store(true);
        std::lock_guard<std::mutex> lock(frameMutex_);
        stagedFullDamage_ = true;
        stagedDamages_.clear();
    }

    void setPipeWireActive(bool active) {
        if (!pwLoop_ || !pwStream_) return;
        pw_thread_loop_lock(pwLoop_);
        int rc = pw_stream_set_active(pwStream_, active);
        pw_thread_loop_unlock(pwLoop_);
        if (rc >= 0) {
            pwIdlePaused_.store(!active);
            if (active) {
                pwResumeDeadlineMs_.store(svncMonotonicMillis() + 2000);
            } else {
                pwResumeDeadlineMs_.store(0);
            }
        }
    }

    void subscribeScreenSaverSignals() {
        if (!bus_) return;
        sd_bus_match_signal(bus_, &screenSaverSlot_, nullptr, nullptr,
                            kScreenSaverIface, "ActiveChanged", onScreenSaverActiveChanged, this);
        sd_bus_match_signal(bus_, &gnomeScreenSaverSlot_, nullptr, nullptr,
                            kGnomeScreenSaverIface, "ActiveChanged", onScreenSaverActiveChanged, this);
    }

    void clearScreenSaverSlots() {
        if (screenSaverSlot_) {
            sd_bus_slot_unref(screenSaverSlot_);
            screenSaverSlot_ = nullptr;
        }
        if (gnomeScreenSaverSlot_) {
            sd_bus_slot_unref(gnomeScreenSaverSlot_);
            gnomeScreenSaverSlot_ = nullptr;
        }
    }

    bool queryScreenSaverService(const char *dest, const char *path, const char *iface) {
        if (!bus_) return false;
        sd_bus_message *m = nullptr;
        if (sd_bus_message_new_method_call(bus_, &m, dest, path, iface, "GetActive") < 0) return false;
        sd_bus_error err = SD_BUS_ERROR_NULL;
        sd_bus_message *reply = nullptr;
        int rc = sd_bus_call(bus_, m, 50000 /* 50ms */, &err, &reply);
        sd_bus_message_unref(m);
        sd_bus_error_free(&err);
        if (rc < 0 || !reply) {
            if (reply) sd_bus_message_unref(reply);
            return false;
        }
        int active = 0;
        bool ok = sd_bus_message_read(reply, "b", &active) >= 0 && active != 0;
        sd_bus_message_unref(reply);
        return ok;
    }

    bool queryScreenLocked() {
        if (queryScreenSaverService(kScreenSaverBus, "/org/freedesktop/ScreenSaver", kScreenSaverIface)) return true;
        if (queryScreenSaverService(kScreenSaverBus, "/ScreenSaver", kScreenSaverIface)) return true;
        if (queryScreenSaverService(kGnomeScreenSaverBus, "/org/gnome/ScreenSaver", kGnomeScreenSaverIface)) return true;
        return false;
    }

    static int onScreenSaverActiveChanged(sd_bus_message *m, void *userdata, sd_bus_error *) {
        auto *self = static_cast<PortalBackend *>(userdata);
        int active = 0;
        if (sd_bus_message_read(m, "b", &active) < 0) return 0;
        const bool locked = (active != 0);
        bool promoteStashed = false;
        const bool shouldRestore = self->lifecycle_.onScreenLockChanged(
            locked, svncMonotonicMillis(), !self->restoreToken_.empty(),
            !self->stashedLockRestoreToken_.empty(), promoteStashed);
        if (promoteStashed) {
            self->restoreToken_ = std::move(self->stashedLockRestoreToken_);
            self->stashedLockRestoreToken_.clear();
            fprintf(stderr, "portal.locked: correlated recent session close with screen lock; preserving token\n");
        }
        if (shouldRestore) {
            fprintf(stderr, "portal.unlock: desktop unlocked; restoring sharing session with saved token\n");
            if (!self->beginPortalSession()) {
                self->failPortal("Failed to restore xdg-desktop-portal session after unlock");
            }
        }
        return 0;
    }

    void sendFireAndForget(sd_bus_message *m) {
        if (!bus_ || !m) return;
        sd_bus_message_set_expect_reply(m, 0);
        sd_bus_send(bus_, m, nullptr);
    }

    bool getPortalUintProperty(const char *iface, const char *prop, uint32_t &out) {
        sd_bus_error err = SD_BUS_ERROR_NULL;
        sd_bus_message *reply = nullptr;
        int rc = sd_bus_call_method(bus_, kPortalBusName, kPortalObjectPath,
                                    "org.freedesktop.DBus.Properties", "Get",
                                    &err, &reply, "ss", iface, prop);
        sd_bus_error_free(&err);
        if (rc < 0 || !reply) {
            if (reply) sd_bus_message_unref(reply);
            return false;
        }
        bool ok = sd_bus_message_enter_container(reply, 'v', "u") >= 0 &&
                  sd_bus_message_read(reply, "u", &out) >= 0;
        sd_bus_message_unref(reply);
        return ok;
    }

    std::string nextToken(const char *prefix) {
        return std::string(prefix) + "_" + std::to_string(getpid()) + "_" + std::to_string(++tokenCounter_);
    }

    std::string requestPathForToken(const std::string &token) const {
        return "/org/freedesktop/portal/desktop/request/" + senderSanitized_ + "/" + token;
    }

    void clearCallSlot() {
        if (callSlot_) {
            sd_bus_slot_unref(callSlot_);
            callSlot_ = nullptr;
        }
    }

    void clearRequestSlot() {
        if (requestSlot_) {
            sd_bus_slot_unref(requestSlot_);
            requestSlot_ = nullptr;
        }
    }

    void cancelClipboardReadSlot() {
        if (pendingClipRead_) {
            if (pendingClipRead_->slot) {
                sd_bus_slot_unref(pendingClipRead_->slot);
                pendingClipRead_->slot = nullptr;
            }
            delete pendingClipRead_;
            pendingClipRead_ = nullptr;
        }
    }

    void invalidatePendingClipboard() {
        pendingClipboard_.invalidate();
        cancelClipboardReadSlot();
        closeClipboardRead();
    }

    void clearClipboardSlots() {
        if (clipOwnerSlot_) {
            sd_bus_slot_unref(clipOwnerSlot_);
            clipOwnerSlot_ = nullptr;
        }
        if (clipTransferSlot_) {
            sd_bus_slot_unref(clipTransferSlot_);
            clipTransferSlot_ = nullptr;
        }
        cancelClipboardReadSlot();
        for (auto *pw : pendingClipWrites_) {
            if (pw->slot) sd_bus_slot_unref(pw->slot);
            delete pw;
        }
        pendingClipWrites_.clear();
    }

    void clearPortalSlots() {
        clearCallSlot();
        clearRequestSlot();
        clearClipboardSlots();
        if (sessionClosedSlot_) {
            sd_bus_slot_unref(sessionClosedSlot_);
            sessionClosedSlot_ = nullptr;
        }
    }

    void closePortalSession() {
        if (bus_ && !sessionHandle_.empty()) {
            sd_bus_message *m = nullptr;
            if (sd_bus_message_new_method_call(bus_, &m, kPortalBusName, sessionHandle_.c_str(),
                                               kSessionIface, "Close") >= 0) {
                sendFireAndForget(m);
                sd_bus_flush(bus_);
                sd_bus_message_unref(m);
            }
        }
        sessionHandle_.clear();
        pendingSessionToken_.clear();
        clipboardEnabled_ = false;
        invalidatePendingClipboard();
        outboundClipboardText_.clear();
        pipewireNodeId_ = 0;
        streamLogicalW_ = 0;
        streamLogicalH_ = 0;
        grantedDevices_ = 0;
        keyOwners_.clear();
        memset(buttonOwners_, 0, sizeof(buttonOwners_));
    }

    bool subscribeRequestResponse(const std::string &token, sd_bus_message_handler_t handler) {
        clearRequestSlot();
        std::string path = requestPathForToken(token);
        return sd_bus_match_signal(bus_, &requestSlot_, kPortalBusName, path.c_str(),
                                   kRequestIface, "Response", handler, this) >= 0;
    }

    static bool appendDictString(sd_bus_message *m, const char *key, const char *val) {
        return sd_bus_message_open_container(m, 'e', "sv") >= 0 &&
               sd_bus_message_append(m, "s", key) >= 0 &&
               sd_bus_message_open_container(m, 'v', "s") >= 0 &&
               sd_bus_message_append(m, "s", val) >= 0 &&
               sd_bus_message_close_container(m) >= 0 &&
               sd_bus_message_close_container(m) >= 0;
    }

    static bool appendDictUint32(sd_bus_message *m, const char *key, uint32_t val) {
        return sd_bus_message_open_container(m, 'e', "sv") >= 0 &&
               sd_bus_message_append(m, "s", key) >= 0 &&
               sd_bus_message_open_container(m, 'v', "u") >= 0 &&
               sd_bus_message_append(m, "u", val) >= 0 &&
               sd_bus_message_close_container(m) >= 0 &&
               sd_bus_message_close_container(m) >= 0;
    }

    static bool appendDictBool(sd_bus_message *m, const char *key, int val) {
        return sd_bus_message_open_container(m, 'e', "sv") >= 0 &&
               sd_bus_message_append(m, "s", key) >= 0 &&
               sd_bus_message_open_container(m, 'v', "b") >= 0 &&
               sd_bus_message_append(m, "b", val) >= 0 &&
               sd_bus_message_close_container(m) >= 0 &&
               sd_bus_message_close_container(m) >= 0;
    }

    bool invokePortalAsync(sd_bus_message *m, sd_bus_message_handler_t handler) {
        clearCallSlot();
        int rc = sd_bus_call_async(bus_, &callSlot_, m, handler, this, 0);
        sd_bus_flush(bus_);
        return rc >= 0;
    }

    bool beginPortalSession() {
        stopPipeWire();
        clearPortalSlots();
        closePortalSession();
        portalError_.clear();

        std::string reqToken = nextToken("svnc_create");
        pendingSessionToken_ = nextToken("svnc_sess");
        if (!subscribeRequestResponse(reqToken, onCreateSessionResponse)) return false;

        const char *iface = hasRemoteDesktop_ ? kRemoteDesktopIface : kScreenCastIface;
        sd_bus_message *m = nullptr;
        if (sd_bus_message_new_method_call(bus_, &m, kPortalBusName, kPortalObjectPath,
                                           iface, "CreateSession") < 0) {
            return false;
        }
        bool ok = sd_bus_message_open_container(m, 'a', "{sv}") >= 0 &&
                  appendDictString(m, "handle_token", reqToken.c_str()) &&
                  appendDictString(m, "session_handle_token", pendingSessionToken_.c_str()) &&
                  sd_bus_message_close_container(m) >= 0;
        if (!ok) {
            sd_bus_message_unref(m);
            return false;
        }
        lifecycle_.state = SvncPortalState::CreatingSession;
        bool sent = invokePortalAsync(m, onPortalCallError);
        sd_bus_message_unref(m);
        return sent;
    }

    bool sendSelectDevices() {
        std::string reqToken = nextToken("svnc_dev");
        if (!subscribeRequestResponse(reqToken, onSelectDevicesResponse)) return false;

        sd_bus_message *m = nullptr;
        if (sd_bus_message_new_method_call(bus_, &m, kPortalBusName, kPortalObjectPath,
                                           kRemoteDesktopIface, "SelectDevices") < 0) {
            return false;
        }
        bool ok = sd_bus_message_append(m, "o", sessionHandle_.c_str()) >= 0 &&
                  sd_bus_message_open_container(m, 'a', "{sv}") >= 0 &&
                  appendDictString(m, "handle_token", reqToken.c_str()) &&
                  appendDictUint32(m, "types", kDeviceKeyboard | kDevicePointer);
        if (ok && remoteDesktopVer_ >= 2) {
            ok = appendDictUint32(m, "persist_mode", kPersistExplicitlyRevoked);
            if (ok && !restoreToken_.empty()) {
                ok = appendDictString(m, "restore_token", restoreToken_.c_str());
            }
        }
        ok = ok && sd_bus_message_close_container(m) >= 0;
        if (!ok) {
            sd_bus_message_unref(m);
            return false;
        }
        lifecycle_.state = SvncPortalState::SelectingDevices;
        bool sent = invokePortalAsync(m, onPortalCallError);
        sd_bus_message_unref(m);
        return sent;
    }

    bool sendSelectSources() {
        std::string reqToken = nextToken("svnc_src");
        if (!subscribeRequestResponse(reqToken, onSelectSourcesResponse)) return false;

        sd_bus_message *m = nullptr;
        if (sd_bus_message_new_method_call(bus_, &m, kPortalBusName, kPortalObjectPath,
                                           kScreenCastIface, "SelectSources") < 0) {
            return false;
        }
        bool ok = sd_bus_message_append(m, "o", sessionHandle_.c_str()) >= 0 &&
                  sd_bus_message_open_container(m, 'a', "{sv}") >= 0 &&
                  appendDictString(m, "handle_token", reqToken.c_str()) &&
                  appendDictUint32(m, "types", kSourceMonitor) &&
                  appendDictBool(m, "multiple", 0) &&
                  appendDictUint32(m, "cursor_mode", cursorMode_);
        // For pure ScreenCast (view-only), persist_mode & restore_token go on SelectSources (v4+).
        if (ok && !hasRemoteDesktop_ && screenCastVer_ >= 4) {
            ok = appendDictUint32(m, "persist_mode", kPersistExplicitlyRevoked);
            if (ok && !restoreToken_.empty()) {
                ok = appendDictString(m, "restore_token", restoreToken_.c_str());
            }
        }
        ok = ok && sd_bus_message_close_container(m) >= 0;
        if (!ok) {
            sd_bus_message_unref(m);
            return false;
        }
        lifecycle_.state = SvncPortalState::SelectingSources;
        bool sent = invokePortalAsync(m, onPortalCallError);
        sd_bus_message_unref(m);
        return sent;
    }

    bool sendRequestClipboardAsync() {
        sd_bus_message *m = nullptr;
        if (sd_bus_message_new_method_call(bus_, &m, kPortalBusName, kPortalObjectPath,
                                           kClipboardIface, "RequestClipboard") < 0) {
            return false;
        }
        bool ok = sd_bus_message_append(m, "o", sessionHandle_.c_str()) >= 0 &&
                  sd_bus_message_open_container(m, 'a', "{sv}") >= 0 &&
                  sd_bus_message_close_container(m) >= 0;
        if (!ok) {
            sd_bus_message_unref(m);
            return false;
        }
        lifecycle_.state = SvncPortalState::RequestingClipboard;
        bool sent = invokePortalAsync(m, onRequestClipboardReply);
        sd_bus_message_unref(m);
        return sent;
    }

    bool sendStartSession() {
        std::string reqToken = nextToken("svnc_start");
        if (!subscribeRequestResponse(reqToken, onStartResponse)) return false;

        const char *iface = hasRemoteDesktop_ ? kRemoteDesktopIface : kScreenCastIface;
        sd_bus_message *m = nullptr;
        if (sd_bus_message_new_method_call(bus_, &m, kPortalBusName, kPortalObjectPath,
                                           iface, "Start") < 0) {
            return false;
        }
        bool ok = sd_bus_message_append(m, "os", sessionHandle_.c_str(), "") >= 0 &&
                  sd_bus_message_open_container(m, 'a', "{sv}") >= 0 &&
                  appendDictString(m, "handle_token", reqToken.c_str()) &&
                  sd_bus_message_close_container(m) >= 0;
        if (!ok) {
            sd_bus_message_unref(m);
            return false;
        }
        lifecycle_.state = SvncPortalState::Starting;
        bool sent = invokePortalAsync(m, onPortalCallError);
        sd_bus_message_unref(m);
        return sent;
    }

    bool sendOpenPipeWireRemoteAsync() {
        sd_bus_message *m = nullptr;
        if (sd_bus_message_new_method_call(bus_, &m, kPortalBusName, kPortalObjectPath,
                                           kScreenCastIface, "OpenPipeWireRemote") < 0) {
            return false;
        }
        bool ok = sd_bus_message_append(m, "o", sessionHandle_.c_str()) >= 0 &&
                  sd_bus_message_open_container(m, 'a', "{sv}") >= 0 &&
                  sd_bus_message_close_container(m) >= 0;
        if (!ok) {
            sd_bus_message_unref(m);
            return false;
        }
        lifecycle_.state = SvncPortalState::OpeningPipeWire;
        bool sent = invokePortalAsync(m, onOpenPipeWireReply);
        sd_bus_message_unref(m);
        return sent;
    }

    // ---- Portal D-Bus Response Handlers ----

    static int onPortalCallError(sd_bus_message *m, void *userdata, sd_bus_error *) {
        auto *self = static_cast<PortalBackend *>(userdata);
        self->clearCallSlot();
        if (sd_bus_message_is_method_error(m, nullptr)) {
            const sd_bus_error *e = sd_bus_message_get_error(m);
            self->failPortal(e && e->message ? e->message : "portal D-Bus call failed");
        }
        return 0;
    }

    static int onRequestClipboardReply(sd_bus_message *m, void *userdata, sd_bus_error *) {
        auto *self = static_cast<PortalBackend *>(userdata);
        self->clearCallSlot();
        if (sd_bus_message_is_method_error(m, nullptr)) {
            const sd_bus_error *e = sd_bus_message_get_error(m);
            fprintf(stderr, "portal.clipboard: RequestClipboard unavailable: %s\n",
                    (e && e->message) ? e->message : "unsupported");
        }
        if (!self->sendStartSession()) self->failPortal("Start session call failed");
        return 0;
    }

    static int onOpenPipeWireReply(sd_bus_message *m, void *userdata, sd_bus_error *) {
        auto *self = static_cast<PortalBackend *>(userdata);
        self->clearCallSlot();
        if (sd_bus_message_is_method_error(m, nullptr)) {
            const sd_bus_error *e = sd_bus_message_get_error(m);
            self->failPortal((e && e->message) ? e->message : "OpenPipeWireRemote failed");
            return 0;
        }
        int rawFd = -1;
        int dupFd = -1;
        if (sd_bus_message_read(m, "h", &rawFd) >= 0 && rawFd >= 0) {
            dupFd = fcntl(rawFd, F_DUPFD_CLOEXEC, 0);
        }
        if (dupFd < 0) {
            self->failPortal("Invalid PipeWire file descriptor from portal");
            return 0;
        }
        if (!self->startPipeWireStream(dupFd)) {
            self->failPortal("PipeWire stream setup failed");
            return 0;
        }
        self->lifecycle_.state = SvncPortalState::Streaming;
        return 0;
    }

    void clearRestoreToken() {
        stashedLockRestoreToken_.clear();
        if (!restoreToken_.empty()) {
            restoreToken_.clear();
            svncRemoveRestoreToken(tokenPath_);
        }
    }

    void handleAuthorizationDenied(const std::string &reason) {
        fprintf(stderr, "portal.denied: %s\n", reason.c_str());
        portalError_ = reason;
        clearRestoreToken();
        stopPipeWire();
        clearPortalSlots();
        closePortalSession();
        bool clearToken = false;
        lifecycle_.onAuthorizationDenied(hasClients_.load(), clearToken);
        if (clearToken) clearRestoreToken();
    }

    void failPortal(const std::string &reason) {
        fprintf(stderr, "portal.error: %s\n", reason.c_str());
        portalError_ = reason;
        stopPipeWire();
        clearPortalSlots();
        closePortalSession();
        const bool locked = lifecycle_.screenLocked || queryScreenLocked();
        lifecycle_.onTechnicalFailure(locked, hasClients_.load());
    }

    static int onCreateSessionResponse(sd_bus_message *m, void *userdata, sd_bus_error *) {
        auto *self = static_cast<PortalBackend *>(userdata);
        self->clearRequestSlot();
        uint32_t response = 2;
        if (sd_bus_message_read(m, "u", &response) < 0 || response != 0) {
            if (response == 1) {
                self->handleAuthorizationDenied("CreateSession cancelled by user");
            } else {
                self->failPortal("CreateSession rejected by portal");
            }
            return 0;
        }
        std::string handle;
        if (sd_bus_message_enter_container(m, 'a', "{sv}") >= 0) {
            while (sd_bus_message_enter_container(m, 'e', "sv") > 0) {
                const char *key = nullptr;
                if (sd_bus_message_read(m, "s", &key) >= 0 && key && !strcmp(key, "session_handle")) {
                    const char *val = nullptr;
                    const char *contents = nullptr;
                    char type = 0;
                    if (sd_bus_message_peek_type(m, &type, &contents) > 0 && type == 'v' && contents &&
                        (!strcmp(contents, "s") || !strcmp(contents, "o"))) {
                        if (sd_bus_message_enter_container(m, 'v', contents) >= 0) {
                            if (sd_bus_message_read(m, contents, &val) >= 0 && val) handle = val;
                            sd_bus_message_exit_container(m);
                        }
                    } else {
                        sd_bus_message_skip(m, "v");
                    }
                } else {
                    sd_bus_message_skip(m, "v");
                }
                sd_bus_message_exit_container(m);
            }
            sd_bus_message_exit_container(m);
        }
        if (handle.empty() && !self->pendingSessionToken_.empty()) {
            // Fallback for older xdg-desktop-portal versions that omit session_handle in results.
            handle = "/org/freedesktop/portal/desktop/session/" + self->senderSanitized_ + "/" +
                     self->pendingSessionToken_;
        }
        if (handle.empty()) {
            self->failPortal("CreateSession returned empty session_handle");
            return 0;
        }
        self->sessionHandle_ = std::move(handle);
        sd_bus_match_signal(self->bus_, &self->sessionClosedSlot_, kPortalBusName,
                            self->sessionHandle_.c_str(), kSessionIface, "Closed",
                            onSessionClosed, self);

        if (self->hasRemoteDesktop_) {
            if (!self->sendSelectDevices()) self->failPortal("SelectDevices call failed");
        } else {
            if (!self->sendSelectSources()) self->failPortal("SelectSources call failed");
        }
        return 0;
    }

    static int onSelectDevicesResponse(sd_bus_message *m, void *userdata, sd_bus_error *) {
        auto *self = static_cast<PortalBackend *>(userdata);
        self->clearRequestSlot();
        uint32_t response = 2;
        if (sd_bus_message_read(m, "u", &response) < 0 || response != 0) {
            if (response == 1) {
                self->handleAuthorizationDenied("SelectDevices cancelled by user");
            } else {
                self->failPortal("SelectDevices rejected by portal");
            }
            return 0;
        }
        if (!self->sendSelectSources()) self->failPortal("SelectSources call failed");
        return 0;
    }

    static int onSelectSourcesResponse(sd_bus_message *m, void *userdata, sd_bus_error *) {
        auto *self = static_cast<PortalBackend *>(userdata);
        self->clearRequestSlot();
        uint32_t response = 2;
        if (sd_bus_message_read(m, "u", &response) < 0 || response != 0) {
            if (response == 1) {
                self->handleAuthorizationDenied("SelectSources cancelled by user");
            } else {
                self->failPortal("SelectSources rejected by portal");
            }
            return 0;
        }
        if (self->hasClipboardPortal_) {
            if (!self->sendRequestClipboardAsync()) {
                if (!self->sendStartSession()) self->failPortal("Start session call failed");
            }
        } else {
            if (!self->sendStartSession()) self->failPortal("Start session call failed");
        }
        return 0;
    }

    static int onStartResponse(sd_bus_message *m, void *userdata, sd_bus_error *) {
        auto *self = static_cast<PortalBackend *>(userdata);
        self->clearRequestSlot();
        uint32_t response = 2;
        if (sd_bus_message_read(m, "u", &response) < 0 || response != 0) {
            if (response == 1) {
                self->handleAuthorizationDenied("Desktop sharing authorization cancelled by user");
            } else {
                self->clearRestoreToken();
                self->failPortal("Portal Start failed");
            }
            return 0;
        }

        uint32_t nodeId = 0;
        int32_t logicalW = 0, logicalH = 0;
        uint32_t devices = 0;
        int clipEnabled = 0;
        std::string newToken;

        if (sd_bus_message_enter_container(m, 'a', "{sv}") >= 0) {
            while (sd_bus_message_enter_container(m, 'e', "sv") > 0) {
                const char *key = nullptr;
                if (sd_bus_message_read(m, "s", &key) < 0 || !key) {
                    sd_bus_message_skip(m, "v");
                    sd_bus_message_exit_container(m);
                    continue;
                }
                if (!strcmp(key, "restore_token")) {
                    const char *tok = nullptr;
                    if (sd_bus_message_enter_container(m, 'v', "s") >= 0) {
                        if (sd_bus_message_read(m, "s", &tok) >= 0 && tok) newToken = tok;
                        sd_bus_message_exit_container(m);
                    } else {
                        sd_bus_message_skip(m, "v");
                    }
                } else if (!strcmp(key, "devices")) {
                    if (sd_bus_message_enter_container(m, 'v', "u") >= 0) {
                        sd_bus_message_read(m, "u", &devices);
                        sd_bus_message_exit_container(m);
                    } else {
                        sd_bus_message_skip(m, "v");
                    }
                } else if (!strcmp(key, "clipboard_enabled")) {
                    if (sd_bus_message_enter_container(m, 'v', "b") >= 0) {
                        sd_bus_message_read(m, "b", &clipEnabled);
                        sd_bus_message_exit_container(m);
                    } else {
                        sd_bus_message_skip(m, "v");
                    }
                } else if (!strcmp(key, "streams")) {
                    if (sd_bus_message_enter_container(m, 'v', "a(ua{sv})") >= 0) {
                        if (sd_bus_message_enter_container(m, 'a', "(ua{sv})") >= 0) {
                            while (sd_bus_message_enter_container(m, 'r', "ua{sv}") > 0) {
                                uint32_t streamId = 0;
                                int32_t sw = 0, sh = 0;
                                sd_bus_message_read(m, "u", &streamId);
                                if (sd_bus_message_enter_container(m, 'a', "{sv}") >= 0) {
                                    while (sd_bus_message_enter_container(m, 'e', "sv") > 0) {
                                        const char *pk = nullptr;
                                        if (sd_bus_message_read(m, "s", &pk) >= 0 && pk && !strcmp(pk, "size")) {
                                            if (sd_bus_message_enter_container(m, 'v', "(ii)") >= 0) {
                                                sd_bus_message_read(m, "(ii)", &sw, &sh);
                                                sd_bus_message_exit_container(m);
                                            } else {
                                                sd_bus_message_skip(m, "v");
                                            }
                                        } else {
                                            sd_bus_message_skip(m, "v");
                                        }
                                        sd_bus_message_exit_container(m);
                                    }
                                    sd_bus_message_exit_container(m);
                                }
                                if (nodeId == 0 && streamId != 0) {
                                    nodeId = streamId;
                                    logicalW = sw;
                                    logicalH = sh;
                                }
                                sd_bus_message_exit_container(m);
                            }
                            sd_bus_message_exit_container(m);
                        }
                        sd_bus_message_exit_container(m);
                    } else {
                        sd_bus_message_skip(m, "v");
                    }
                } else {
                    sd_bus_message_skip(m, "v");
                }
                sd_bus_message_exit_container(m);
            }
            sd_bus_message_exit_container(m);
        }

        if (!newToken.empty()) {
            self->restoreToken_ = newToken;
            svncWriteRestoreToken(self->tokenPath_, newToken);
        }
        if (nodeId == 0) {
            self->failPortal("Portal Start returned no PipeWire stream");
            return 0;
        }
        self->pipewireNodeId_ = nodeId;
        self->streamLogicalW_ = logicalW;
        self->streamLogicalH_ = logicalH;
        self->grantedDevices_ = devices;
        self->clipboardEnabled_ = (clipEnabled != 0);

        if (self->clipboardEnabled_) {
            sd_bus_match_signal(self->bus_, &self->clipOwnerSlot_, kPortalBusName, kPortalObjectPath,
                                kClipboardIface, "SelectionOwnerChanged", onClipboardOwnerChanged, self);
            sd_bus_match_signal(self->bus_, &self->clipTransferSlot_, kPortalBusName, kPortalObjectPath,
                                kClipboardIface, "SelectionTransfer", onClipboardTransfer, self);
        }

        fprintf(stderr, "portal.ready node=%u logical=%dx%d devices=%u clipboard=%d cursor_mode=%u\n",
                nodeId, logicalW, logicalH, devices, static_cast<int>(self->clipboardEnabled_), self->cursorMode_);

        if (!self->sendOpenPipeWireRemoteAsync()) {
            self->failPortal("OpenPipeWireRemote call failed");
        }
        return 0;
    }

    static int onSessionClosed(sd_bus_message *, void *userdata, sd_bus_error *) {
        auto *self = static_cast<PortalBackend *>(userdata);
        self->stopPipeWire();
        self->clearPortalSlots();
        self->sessionHandle_.clear();
        self->pendingSessionToken_.clear();
        self->clipboardEnabled_ = false;
        self->invalidatePendingClipboard();
        self->outboundClipboardText_.clear();
        self->pipewireNodeId_ = 0;
        self->streamLogicalW_ = 0;
        self->streamLogicalH_ = 0;
        self->grantedDevices_ = 0;
        self->keyOwners_.clear();
        memset(self->buttonOwners_, 0, sizeof(self->buttonOwners_));

        const bool locked = self->lifecycle_.screenLocked || self->queryScreenLocked();
        bool stashToken = false;
        self->lifecycle_.onSessionClosed(locked, svncMonotonicMillis(), stashToken);
        if (stashToken) {
            if (!self->restoreToken_.empty()) {
                self->stashedLockRestoreToken_ = std::move(self->restoreToken_);
                self->restoreToken_.clear();
            }
            fprintf(stderr,
                    "portal.stopped: desktop sharing session closed; stopped capture until explicit reconnect\n");
        } else {
            fprintf(stderr,
                    "portal.locked: desktop sharing session paused while screen is locked; waiting for unlock\n");
        }
        return 0;
    }

    // ---- Portal Input Helpers (True Fire-and-Forget, No Reply Traffic) ----

    void sendPortalMotionAbsolute(double x, double y) {
        sd_bus_message *m = nullptr;
        if (sd_bus_message_new_method_call(bus_, &m, kPortalBusName, kPortalObjectPath,
                                           kRemoteDesktopIface, "NotifyPointerMotionAbsolute") < 0) {
            return;
        }
        bool ok = sd_bus_message_append(m, "o", sessionHandle_.c_str()) >= 0 &&
                  sd_bus_message_open_container(m, 'a', "{sv}") >= 0 &&
                  sd_bus_message_close_container(m) >= 0 &&
                  sd_bus_message_append(m, "udd", pipewireNodeId_, x, y) >= 0;
        if (ok) sendFireAndForget(m);
        sd_bus_message_unref(m);
    }

    void sendPortalButton(uint32_t button, uint32_t state) {
        sd_bus_message *m = nullptr;
        if (sd_bus_message_new_method_call(bus_, &m, kPortalBusName, kPortalObjectPath,
                                           kRemoteDesktopIface, "NotifyPointerButton") < 0) {
            return;
        }
        bool ok = sd_bus_message_append(m, "o", sessionHandle_.c_str()) >= 0 &&
                  sd_bus_message_open_container(m, 'a', "{sv}") >= 0 &&
                  sd_bus_message_close_container(m) >= 0 &&
                  sd_bus_message_append(m, "iu", static_cast<int32_t>(button), state) >= 0;
        if (ok) sendFireAndForget(m);
        sd_bus_message_unref(m);
    }

    void sendPortalAxisDiscrete(uint32_t axis, int32_t steps) {
        sd_bus_message *m = nullptr;
        if (sd_bus_message_new_method_call(bus_, &m, kPortalBusName, kPortalObjectPath,
                                           kRemoteDesktopIface, "NotifyPointerAxisDiscrete") < 0) {
            return;
        }
        bool ok = sd_bus_message_append(m, "o", sessionHandle_.c_str()) >= 0 &&
                  sd_bus_message_open_container(m, 'a', "{sv}") >= 0 &&
                  sd_bus_message_close_container(m) >= 0 &&
                  sd_bus_message_append(m, "ui", axis, steps) >= 0;
        if (ok) sendFireAndForget(m);
        sd_bus_message_unref(m);
    }

    void sendPortalKeysym(rfbKeySym sym, uint32_t state) {
        sd_bus_message *m = nullptr;
        if (sd_bus_message_new_method_call(bus_, &m, kPortalBusName, kPortalObjectPath,
                                           kRemoteDesktopIface, "NotifyKeyboardKeysym") < 0) {
            return;
        }
        bool ok = sd_bus_message_append(m, "o", sessionHandle_.c_str()) >= 0 &&
                  sd_bus_message_open_container(m, 'a', "{sv}") >= 0 &&
                  sd_bus_message_close_container(m) >= 0 &&
                  sd_bus_message_append(m, "iu", static_cast<int32_t>(sym), state) >= 0;
        if (ok) sendFireAndForget(m);
        sd_bus_message_unref(m);
    }

    // ---- Portal Clipboard Handlers (Fully Async) ----

    static int onClipboardOwnerChanged(sd_bus_message *m, void *userdata, sd_bus_error *) {
        auto *self = static_cast<PortalBackend *>(userdata);
        const char *sess = nullptr;
        if (sd_bus_message_read(m, "o", &sess) < 0 || !sess || self->sessionHandle_ != sess) return 0;

        int isOwner = 0;
        std::vector<std::string> mimes;
        if (sd_bus_message_enter_container(m, 'a', "{sv}") >= 0) {
            while (sd_bus_message_enter_container(m, 'e', "sv") > 0) {
                const char *key = nullptr;
                if (sd_bus_message_read(m, "s", &key) >= 0 && key) {
                    if (!strcmp(key, "session_is_owner")) {
                        if (sd_bus_message_enter_container(m, 'v', "b") >= 0) {
                            sd_bus_message_read(m, "b", &isOwner);
                            sd_bus_message_exit_container(m);
                        } else {
                            sd_bus_message_skip(m, "v");
                        }
                    } else if (!strcmp(key, "mime_types")) {
                        if (sd_bus_message_enter_container(m, 'v', "as") >= 0) {
                            if (sd_bus_message_enter_container(m, 'a', "s") >= 0) {
                                const char *mt = nullptr;
                                while (sd_bus_message_read(m, "s", &mt) > 0) {
                                    if (mt && mimes.size() < 128) mimes.emplace_back(mt);
                                }
                                sd_bus_message_exit_container(m);
                            }
                            sd_bus_message_exit_container(m);
                        } else {
                            sd_bus_message_skip(m, "v");
                        }
                    } else {
                        sd_bus_message_skip(m, "v");
                    }
                } else {
                    sd_bus_message_skip(m, "v");
                }
                sd_bus_message_exit_container(m);
            }
            sd_bus_message_exit_container(m);
        }

        // Always invalidate any unsent pending clipboard content and in-flight read
        // before early returns (e.g. cleared clipboard, non-text MIME, or own selection).
        self->invalidatePendingClipboard();
        if (isOwner) return 0;
        self->outboundClipboardText_.clear();

        const char *preferred[] = {"text/plain;charset=utf-8", "UTF8_STRING", "text/plain"};
        const char *chosen = nullptr;
        for (const char *p : preferred) {
            if (std::find(mimes.begin(), mimes.end(), p) != mimes.end()) {
                chosen = p;
                break;
            }
        }
        if (!chosen) return 0;

        const uint64_t readGen = self->pendingClipboard_.beginRead();
        sd_bus_message *req = nullptr;
        if (sd_bus_message_new_method_call(self->bus_, &req, kPortalBusName, kPortalObjectPath,
                                           kClipboardIface, "SelectionRead") >= 0) {
            if (sd_bus_message_append(req, "os", self->sessionHandle_.c_str(), chosen) >= 0) {
                auto *pr = new PendingClipboardRead{self, nullptr, self->sessionHandle_, readGen};
                if (sd_bus_call_async(self->bus_, &pr->slot, req, onClipboardReadReply, pr, 0) < 0) {
                    delete pr;
                } else {
                    self->pendingClipRead_ = pr;
                    sd_bus_flush(self->bus_);
                }
            }
            sd_bus_message_unref(req);
        }
        return 0;
    }

    static int onClipboardReadReply(sd_bus_message *m, void *userdata, sd_bus_error *) {
        auto *pr = static_cast<PendingClipboardRead *>(userdata);
        PortalBackend *self = pr->backend;
        if (self->pendingClipRead_ == pr) {
            self->pendingClipRead_ = nullptr;
        }
        if (pr->slot) {
            sd_bus_slot_unref(pr->slot);
            pr->slot = nullptr;
        }
        const bool current = (pr->generation == self->pendingClipboard_.generation) &&
                             (pr->session == self->sessionHandle_);
        const uint64_t readGen = pr->generation;
        delete pr;

        if (!current || sd_bus_message_is_method_error(m, nullptr)) return 0;
        int rawFd = -1;
        if (sd_bus_message_read(m, "h", &rawFd) < 0 || rawFd < 0) return 0;
        int dupFd = fcntl(rawFd, F_DUPFD_CLOEXEC, 0);
        if (dupFd < 0) return 0;
        int flags = fcntl(dupFd, F_GETFL, 0);
        if (flags >= 0) fcntl(dupFd, F_SETFL, flags | O_NONBLOCK);
        self->closeClipboardRead();
        self->clipboardReadFd_ = dupFd;
        self->clipboardReadGen_ = readGen;
        self->clipboardReadDeadline_ = svncMonotonicMillis() + 2000;
        self->clipboardReadBuf_.clear();
        return 0;
    }

    static int onClipboardTransfer(sd_bus_message *m, void *userdata, sd_bus_error *) {
        auto *self = static_cast<PortalBackend *>(userdata);
        const char *sess = nullptr;
        const char *mime = nullptr;
        uint32_t serial = 0;
        if (sd_bus_message_read(m, "osu", &sess, &mime, &serial) < 0 ||
            !sess || self->sessionHandle_ != sess) {
            return 0;
        }
        if (self->pendingClipWrites_.size() >= 16) return 0;

        sd_bus_message *req = nullptr;
        if (sd_bus_message_new_method_call(self->bus_, &req, kPortalBusName, kPortalObjectPath,
                                           kClipboardIface, "SelectionWrite") < 0) {
            return 0;
        }
        if (sd_bus_message_append(req, "ou", self->sessionHandle_.c_str(), serial) < 0) {
            sd_bus_message_unref(req);
            return 0;
        }
        auto *pw = new PendingClipboardWrite{self, nullptr, self->sessionHandle_, serial, self->outboundClipboardText_};
        if (sd_bus_call_async(self->bus_, &pw->slot, req, onClipboardWriteReply, pw, 0) < 0) {
            delete pw;
        } else {
            self->pendingClipWrites_.insert(pw);
            sd_bus_flush(self->bus_);
        }
        sd_bus_message_unref(req);
        return 0;
    }

    static int onClipboardWriteReply(sd_bus_message *m, void *userdata, sd_bus_error *) {
        auto *pw = static_cast<PendingClipboardWrite *>(userdata);
        PortalBackend *self = pw->backend;
        self->pendingClipWrites_.erase(pw);
        if (pw->slot) {
            sd_bus_slot_unref(pw->slot);
            pw->slot = nullptr;
        }

        bool wrote = false;
        if (!sd_bus_message_is_method_error(m, nullptr)) {
            int rawFd = -1;
            if (sd_bus_message_read(m, "h", &rawFd) >= 0 && rawFd >= 0) {
                int dupFd = fcntl(rawFd, F_DUPFD_CLOEXEC, 0);
                if (dupFd >= 0) {
                    wrote = svncWriteAllNonBlocking(dupFd, pw->text, svncMonotonicMillis, 200);
                    close(dupFd);
                }
            }
        }

        if (self->bus_ && self->sessionHandle_ == pw->session) {
            sd_bus_message *done = nullptr;
            if (sd_bus_message_new_method_call(self->bus_, &done, kPortalBusName, kPortalObjectPath,
                                               kClipboardIface, "SelectionWriteDone") >= 0) {
                if (sd_bus_message_append(done, "oub", pw->session.c_str(), pw->serial, wrote ? 1 : 0) >= 0) {
                    self->sendFireAndForget(done);
                    sd_bus_flush(self->bus_);
                }
                sd_bus_message_unref(done);
            }
        }
        delete pw;
        return 0;
    }

    void closeClipboardRead() {
        if (clipboardReadFd_ >= 0) {
            close(clipboardReadFd_);
            clipboardReadFd_ = -1;
        }
        clipboardReadGen_ = 0;
        clipboardReadBuf_.clear();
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
                if (svncMonotonicMillis() > clipboardReadDeadline_) closeClipboardRead();
                return;
            } else {
                closeClipboardRead();
                return;
            }
        }
    }

    bool pumpDBusNonBlocking() {
        if (!bus_) return false;
        for (;;) {
            int r = sd_bus_process(bus_, nullptr);
            if (r < 0) return false;
            if (r == 0) break;
        }
        sd_bus_flush(bus_);
        return true;
    }

    // ---- PipeWire Stream ----

    bool startPipeWireStream(int pwFd) {
        stopPipeWire();
        pwError_.store(false);
        pwLoop_ = pw_thread_loop_new("svnc-pipewire", nullptr);
        if (!pwLoop_) {
            close(pwFd);
            return false;
        }
        pwContext_ = pw_context_new(pw_thread_loop_get_loop(pwLoop_), nullptr, 0);
        if (!pwContext_) {
            close(pwFd);
            stopPipeWire();
            return false;
        }
        if (pw_thread_loop_start(pwLoop_) < 0) {
            close(pwFd);
            stopPipeWire();
            return false;
        }
        pw_thread_loop_lock(pwLoop_);
        pwCore_ = pw_context_connect_fd(pwContext_, pwFd, nullptr, 0);
        if (!pwCore_) {
            pw_thread_loop_unlock(pwLoop_);
            stopPipeWire();
            return false;
        }
        pw_core_add_listener(pwCore_, &pwCoreListener_, &kPwCoreEvents, this);

        pw_properties *props = pw_properties_new(
            PW_KEY_MEDIA_TYPE, "Video",
            PW_KEY_MEDIA_CATEGORY, "Capture",
            PW_KEY_MEDIA_ROLE, "Screen",
            nullptr);
        pwStream_ = pw_stream_new(pwCore_, "svnc-desktop", props);
        if (!pwStream_) {
            pw_thread_loop_unlock(pwLoop_);
            stopPipeWire();
            return false;
        }
        pw_stream_add_listener(pwStream_, &pwStreamListener_, &kPwStreamEvents, this);

        uint8_t podBuf[1024];
        spa_pod_builder b{};
        spa_pod_builder_init(&b, podBuf, sizeof(podBuf));
        spa_pod_frame objFrame{}, fmtChoiceFrame{};
        spa_pod_builder_push_object(&b, &objFrame, SPA_TYPE_OBJECT_Format, SPA_PARAM_EnumFormat);
        spa_pod_builder_prop(&b, SPA_FORMAT_mediaType, 0);
        spa_pod_builder_id(&b, SPA_MEDIA_TYPE_video);
        spa_pod_builder_prop(&b, SPA_FORMAT_mediaSubtype, 0);
        spa_pod_builder_id(&b, SPA_MEDIA_SUBTYPE_raw);
        spa_pod_builder_prop(&b, SPA_FORMAT_VIDEO_format, 0);
        spa_pod_builder_push_choice(&b, &fmtChoiceFrame, SPA_CHOICE_Enum, 0);
        spa_pod_builder_id(&b, SPA_VIDEO_FORMAT_BGRx); // default
        spa_pod_builder_id(&b, SPA_VIDEO_FORMAT_BGRx);
        spa_pod_builder_id(&b, SPA_VIDEO_FORMAT_BGRA);
        spa_pod_builder_id(&b, SPA_VIDEO_FORMAT_RGBx);
        spa_pod_builder_id(&b, SPA_VIDEO_FORMAT_RGBA);
        spa_pod_builder_pop(&b, &fmtChoiceFrame);

        spa_rectangle defSize{1920, 1080};
        spa_rectangle minSize{1, 1};
        spa_rectangle maxSize{kSvncMaxDimension, kSvncMaxDimension};
        spa_pod_frame sizeChoiceFrame{};
        spa_pod_builder_prop(&b, SPA_FORMAT_VIDEO_size, 0);
        spa_pod_builder_push_choice(&b, &sizeChoiceFrame, SPA_CHOICE_Range, 0);
        spa_pod_builder_rectangle(&b, defSize.width, defSize.height);
        spa_pod_builder_rectangle(&b, minSize.width, minSize.height);
        spa_pod_builder_rectangle(&b, maxSize.width, maxSize.height);
        spa_pod_builder_pop(&b, &sizeChoiceFrame);

        spa_fraction defRate{30, 1};
        spa_fraction minRate{0, 1};
        spa_fraction maxRate{60, 1};
        spa_pod_frame rateChoiceFrame{};
        spa_pod_builder_prop(&b, SPA_FORMAT_VIDEO_framerate, 0);
        spa_pod_builder_push_choice(&b, &rateChoiceFrame, SPA_CHOICE_Range, 0);
        spa_pod_builder_fraction(&b, defRate.num, defRate.denom);
        spa_pod_builder_fraction(&b, minRate.num, minRate.denom);
        spa_pod_builder_fraction(&b, maxRate.num, maxRate.denom);
        spa_pod_builder_pop(&b, &rateChoiceFrame);

        const spa_pod *params[1];
        params[0] = static_cast<const spa_pod *>(spa_pod_builder_pop(&b, &objFrame));

        int rc = pw_stream_connect(
            pwStream_, PW_DIRECTION_INPUT, pipewireNodeId_,
            static_cast<pw_stream_flags>(PW_STREAM_FLAG_AUTOCONNECT | PW_STREAM_FLAG_MAP_BUFFERS),
            params, 1);
        pw_thread_loop_unlock(pwLoop_);
        if (rc < 0) {
            stopPipeWire();
            return false;
        }
        return true;
    }

    void stopPipeWire() {
        pwStreaming_.store(false);
        pwIdlePaused_.store(false);
        pwResumeDeadlineMs_.store(0);
        hasInitialFrame_.store(false);
        needFullRefreshOnResume_.store(false);
        if (pwLoop_) {
            pw_thread_loop_stop(pwLoop_);
        }
        if (pwStream_) {
            pw_stream_destroy(pwStream_);
            pwStream_ = nullptr;
        }
        if (pwCore_) {
            pw_core_disconnect(pwCore_);
            pwCore_ = nullptr;
        }
        if (pwContext_) {
            pw_context_destroy(pwContext_);
            pwContext_ = nullptr;
        }
        if (pwLoop_) {
            pw_thread_loop_destroy(pwLoop_);
            pwLoop_ = nullptr;
        }
        std::lock_guard<std::mutex> lock(frameMutex_);
        hasStagedFrame_ = false;
        stagedDirty_ = false;
        stagedFullDamage_ = false;
        stagedDamages_.clear();
    }

    static void onPwCoreError(void *data, uint32_t id, int seq, int res, const char *message) {
        auto *self = static_cast<PortalBackend *>(data);
        fprintf(stderr, "pipewire.error id=%u seq=%d res=%d msg=%s\n", id, seq, res, message ? message : "");
        if (id == PW_ID_CORE) {
            self->pwStreaming_.store(false);
            self->pwError_.store(true);
        }
    }

    static void onPwStreamStateChanged(void *data, pw_stream_state, pw_stream_state state, const char *error) {
        auto *self = static_cast<PortalBackend *>(data);
        if (state == PW_STREAM_STATE_STREAMING) {
            self->pwStreaming_.store(true);
            self->pwResumeDeadlineMs_.store(0);
        } else {
            self->pwStreaming_.store(false);
            if (state == PW_STREAM_STATE_ERROR) {
                fprintf(stderr, "pipewire.stream_error: %s\n", error ? error : "unknown");
                self->pwError_.store(true);
            }
        }
    }

    static void onPwParamChanged(void *data, uint32_t id, const spa_pod *param) {
        auto *self = static_cast<PortalBackend *>(data);
        if (!param || id != SPA_PARAM_Format) return;
        spa_video_info_raw info{};
        if (spa_format_video_raw_parse(param, &info) < 0) return;
        if (!isSupportedPortalFormat(info.format) || !info.size.width || !info.size.height ||
            info.size.width > kSvncMaxDimension || info.size.height > kSvncMaxDimension ||
            static_cast<size_t>(info.size.width) * info.size.height > kSvncMaxPixels) {
            return;
        }
        self->pwVideoInfo_ = info;

        // Advertise CPU-readable buffers (MemPtr/MemFd) and crop/damage/cursor metadata.
        uint8_t podBuf[2048];
        spa_pod_builder b{};
        spa_pod_builder_init(&b, podBuf, sizeof(podBuf));
        const spa_pod *params[5];
        uint32_t nParams = 0;

        spa_pod_frame bufFrame{};
        spa_pod_builder_push_object(&b, &bufFrame, SPA_TYPE_OBJECT_ParamBuffers, SPA_PARAM_Buffers);
        spa_pod_builder_prop(&b, SPA_PARAM_BUFFERS_dataType, 0);
        spa_pod_builder_int(&b, (1 << SPA_DATA_MemPtr) | (1 << SPA_DATA_MemFd));
        params[nParams++] = static_cast<const spa_pod *>(spa_pod_builder_pop(&b, &bufFrame));

        spa_pod_frame hdrFrame{};
        spa_pod_builder_push_object(&b, &hdrFrame, SPA_TYPE_OBJECT_ParamMeta, SPA_PARAM_Meta);
        spa_pod_builder_prop(&b, SPA_PARAM_META_type, 0);
        spa_pod_builder_id(&b, SPA_META_Header);
        spa_pod_builder_prop(&b, SPA_PARAM_META_size, 0);
        spa_pod_builder_int(&b, static_cast<int32_t>(sizeof(spa_meta_header)));
        params[nParams++] = static_cast<const spa_pod *>(spa_pod_builder_pop(&b, &hdrFrame));

        spa_pod_frame cropFrame{};
        spa_pod_builder_push_object(&b, &cropFrame, SPA_TYPE_OBJECT_ParamMeta, SPA_PARAM_Meta);
        spa_pod_builder_prop(&b, SPA_PARAM_META_type, 0);
        spa_pod_builder_id(&b, SPA_META_VideoCrop);
        spa_pod_builder_prop(&b, SPA_PARAM_META_size, 0);
        spa_pod_builder_int(&b, static_cast<int32_t>(sizeof(spa_meta_region)));
        params[nParams++] = static_cast<const spa_pod *>(spa_pod_builder_pop(&b, &cropFrame));

        spa_pod_frame dmgFrame{};
        spa_pod_builder_push_object(&b, &dmgFrame, SPA_TYPE_OBJECT_ParamMeta, SPA_PARAM_Meta);
        spa_pod_builder_prop(&b, SPA_PARAM_META_type, 0);
        spa_pod_builder_id(&b, SPA_META_VideoDamage);
        spa_pod_builder_prop(&b, SPA_PARAM_META_size, 0);
        spa_pod_frame dmgRange{};
        spa_pod_builder_push_choice(&b, &dmgRange, SPA_CHOICE_Range, 0);
        spa_pod_builder_int(&b, static_cast<int32_t>(sizeof(spa_meta_region) * 16));
        spa_pod_builder_int(&b, static_cast<int32_t>(sizeof(spa_meta_region)));
        spa_pod_builder_int(&b, static_cast<int32_t>(sizeof(spa_meta_region) * 16));
        spa_pod_builder_pop(&b, &dmgRange);
        params[nParams++] = static_cast<const spa_pod *>(spa_pod_builder_pop(&b, &dmgFrame));

        if (self->cursorMode_ == kCursorMetadata) {
            spa_pod_frame curFrame{};
            spa_pod_builder_push_object(&b, &curFrame, SPA_TYPE_OBJECT_ParamMeta, SPA_PARAM_Meta);
            spa_pod_builder_prop(&b, SPA_PARAM_META_type, 0);
            spa_pod_builder_id(&b, SPA_META_Cursor);
            spa_pod_builder_prop(&b, SPA_PARAM_META_size, 0);
            // Offer a range: Mutter only attaches metadata for a 384x384 cursor
            // buffer, while KWin accepts a smaller size. A fixed 256x256 request
            // makes GNOME omit the cursor entirely.
            spa_pod_frame cursorSize{};
            spa_pod_builder_push_choice(&b, &cursorSize, SPA_CHOICE_Range, 0);
            const int32_t cursorMetaMax = static_cast<int32_t>(
                sizeof(spa_meta_cursor) + sizeof(spa_meta_bitmap) +
                kSvncMaxCursorDimension * kSvncMaxCursorDimension * 4);
            spa_pod_builder_int(&b, cursorMetaMax);
            spa_pod_builder_int(&b, static_cast<int32_t>(sizeof(spa_meta_cursor)));
            spa_pod_builder_int(&b, cursorMetaMax);
            spa_pod_builder_pop(&b, &cursorSize);
            params[nParams++] = static_cast<const spa_pod *>(spa_pod_builder_pop(&b, &curFrame));
        }

        if (b.state.offset <= sizeof(podBuf)) {
            pw_stream_update_params(self->pwStream_, params, nParams);
        }
    }

    static void onPwProcess(void *data) {
        auto *self = static_cast<PortalBackend *>(data);
        pw_buffer *latest = nullptr;
        unsigned dropped = 0;
        while (pw_buffer *b = pw_stream_dequeue_buffer(self->pwStream_)) {
            if (latest) {
                pw_stream_queue_buffer(self->pwStream_, latest);
                ++dropped;
            }
            latest = b;
        }
        if (!latest) return;

        // When no RFB clients are connected (after the initial frame established geometry),
        // skip pixel processing and mark a full refresh for the next client reconnect.
        if (!self->hasClients_.load() && self->hasInitialFrame_.load()) {
            self->needFullRefreshOnResume_.store(true);
            pw_stream_queue_buffer(self->pwStream_, latest);
            return;
        }

        spa_buffer *buf = latest->buffer;
        if (buf && buf->n_datas > 0) {
            const bool forceFull = (dropped > 0) || self->needFullRefreshOnResume_.exchange(false);
            self->handlePipeWireBuffer(buf, forceFull);
        }
        pw_stream_queue_buffer(self->pwStream_, latest);
    }

    void handlePipeWireBuffer(spa_buffer *buf, bool droppedIntermediate) {
        const auto &info = pwVideoInfo_;
        if (!info.size.width || !info.size.height) return;
        const int bufW = static_cast<int>(info.size.width);
        const int bufH = static_cast<int>(info.size.height);

        // Extract optional cursor metadata with strict bounds checks (even on cursor-only buffers).
        CursorSnapshot cur{};
        bool haveCursorUpdate = false;
        if (auto *curMeta = spa_buffer_find_meta(buf, SPA_META_Cursor)) {
            if (curMeta->data && curMeta->size >= sizeof(spa_meta_cursor)) {
                auto *mc = static_cast<const spa_meta_cursor *>(curMeta->data);
                if (spa_meta_cursor_is_valid(mc)) {
                    cur.posDirty = true;
                    cur.x = mc->position.x;
                    cur.y = mc->position.y;
                    haveCursorUpdate = true;
                    if (mc->bitmap_offset >= sizeof(spa_meta_cursor) &&
                        mc->bitmap_offset <= curMeta->size &&
                        curMeta->size - mc->bitmap_offset >= sizeof(spa_meta_bitmap)) {
                        auto *mb = SPA_MEMBER(mc, mc->bitmap_offset, const spa_meta_bitmap);
                        if (svncValidateCursorMetaBounds(curMeta->size, sizeof(spa_meta_cursor),
                                                         sizeof(spa_meta_bitmap), mc->bitmap_offset,
                                                         mb->size.width, mb->size.height,
                                                         mb->stride, mb->offset)) {
                            const uint8_t *bmSrc = SPA_MEMBER(mb, mb->offset, const uint8_t);
                            cur.shapeDirty = true;
                            cur.width = mb->size.width;
                            cur.height = mb->size.height;
                            cur.hotX = mc->hotspot.x;
                            cur.hotY = mc->hotspot.y;
                            cur.format = mb->format;
                            cur.pixels.resize(static_cast<size_t>(cur.width) * cur.height * 4);
                            for (uint32_t row = 0; row < cur.height; ++row) {
                                memcpy(cur.pixels.data() + static_cast<size_t>(row) * cur.width * 4,
                                       bmSrc + static_cast<size_t>(row) * mb->stride,
                                       static_cast<size_t>(cur.width) * 4);
                            }
                        }
                    }
                }
            }
        }

        // Skip pixel copy if the buffer header marks pixels corrupted.
        bool pixelsCorrupted = false;
        if (auto *hdr = static_cast<const spa_meta_header *>(
                spa_buffer_find_meta_data(buf, SPA_META_Header, sizeof(spa_meta_header)))) {
            if (hdr->flags & SPA_META_HEADER_FLAG_CORRUPTED) pixelsCorrupted = true;
        }

        // Optional video crop region (used by Mutter/KWin for padded buffers).
        int cropX = 0, cropY = 0, w = bufW, h = bufH;
        if (auto *crop = static_cast<const spa_meta_region *>(
                spa_buffer_find_meta_data(buf, SPA_META_VideoCrop, sizeof(spa_meta_region)))) {
            if (spa_meta_region_is_valid(crop)) {
                int cx1 = std::clamp(crop->region.position.x, 0, bufW);
                int cy1 = std::clamp(crop->region.position.y, 0, bufH);
                int cx2 = std::clamp(crop->region.position.x + static_cast<int>(crop->region.size.width), 0, bufW);
                int cy2 = std::clamp(crop->region.position.y + static_cast<int>(crop->region.size.height), 0, bufH);
                if (cx2 > cx1 && cy2 > cy1) {
                    cropX = cx1;
                    cropY = cy1;
                    w = cx2 - cx1;
                    h = cy2 - cy1;
                }
            }
        }

        const spa_data &d = buf->datas[0];
        const bool chunkCorrupted = d.chunk && ((d.chunk->flags & SPA_CHUNK_FLAG_CORRUPTED) != 0);
        const bool cursorOnlyBuffer = !pixelsCorrupted && !chunkCorrupted && d.chunk && d.chunk->size == 0;
        bool invalidPixelFrame = pixelsCorrupted || chunkCorrupted || !d.chunk;
        const uint8_t *srcBase = nullptr;
        void *mapped = nullptr;
        size_t mappedSize = 0;
        int32_t stride = d.chunk ? d.chunk->stride : 0;
        if (stride <= 0) stride = bufW * 4;

        if (!invalidPixelFrame && !cursorOnlyBuffer) {
            SvncPipeWireFrameBounds bounds{};
            bounds.bufW = static_cast<uint32_t>(bufW);
            bounds.bufH = static_cast<uint32_t>(bufH);
            bounds.cropX = cropX;
            bounds.cropY = cropY;
            bounds.cropW = w;
            bounds.cropH = h;
            bounds.stride = stride;
            bounds.chunkOffset = d.chunk->offset;
            bounds.chunkSize = d.chunk->size;
            bounds.chunkFlags = d.chunk->flags;
            bounds.maxSize = d.maxsize;
            if (!svncValidatePipeWireFrameBounds(bounds)) {
                invalidPixelFrame = true;
            } else if (d.data) {
                // PW_STREAM_FLAG_MAP_BUFFERS maps both MemPtr and MemFd directly into d.data
                // starting at d.mapoffset.
                srcBase = static_cast<const uint8_t *>(d.data) + d.chunk->offset;
            } else if (d.type == SPA_DATA_MemFd && d.fd >= 0) {
                long rawPageSize = sysconf(_SC_PAGESIZE);
                size_t pageSize = rawPageSize > 0 ? static_cast<size_t>(rawPageSize) : 4096u;
                off_t alignedOffset = 0;
                size_t delta = 0;
                if (svncComputeMemFdMapWindow(d.mapoffset, d.maxsize, pageSize,
                                              alignedOffset, delta, mappedSize)) {
                    mapped = mmap(nullptr, mappedSize, PROT_READ, MAP_SHARED, d.fd, alignedOffset);
                    if (mapped != MAP_FAILED) {
                        srcBase = static_cast<const uint8_t *>(mapped) + delta + d.chunk->offset;
                    } else {
                        mapped = nullptr;
                        invalidPixelFrame = true;
                    }
                } else {
                    invalidPixelFrame = true;
                }
            } else {
                invalidPixelFrame = true;
            }
        }

        std::vector<Rect> damages;
        if (!droppedIntermediate) {
            if (auto *dmgMeta = spa_buffer_find_meta(buf, SPA_META_VideoDamage)) {
                spa_meta_region *r = nullptr;
                spa_meta_for_each(r, dmgMeta) {
                    if (spa_meta_region_is_valid(r)) {
                        damages.push_back(Rect{
                            r->region.position.x - cropX,
                            r->region.position.y - cropY,
                            static_cast<int>(r->region.size.width),
                            static_cast<int>(r->region.size.height),
                        });
                    }
                }
            }
        }

        {
            std::lock_guard<std::mutex> lock(frameMutex_);
            if (haveCursorUpdate) {
                if (cur.posDirty) {
                    stagedCursor_.posDirty = true;
                    stagedCursor_.x = cur.x - cropX;
                    stagedCursor_.y = cur.y - cropY;
                }
                if (cur.shapeDirty) {
                    stagedCursor_.shapeDirty = true;
                    stagedCursor_.width = cur.width;
                    stagedCursor_.height = cur.height;
                    stagedCursor_.hotX = cur.hotX;
                    stagedCursor_.hotY = cur.hotY;
                    stagedCursor_.format = cur.format;
                    stagedCursor_.pixels = std::move(cur.pixels);
                }
            }
            if (invalidPixelFrame) {
                // Skipped invalid/corrupted pixel data: force a full refresh once the next valid frame arrives.
                stagedFullDamage_ = true;
                stagedDamages_.clear();
            }
            if (srcBase) {
                const bool resized = (stagedWidth_ != w || stagedHeight_ != h);
                const size_t totalBytes = static_cast<size_t>(w) * h * 4;
                if (resized || stagedPixels_.size() != totalBytes) {
                    stagedPixels_.resize(totalBytes);
                    stagedWidth_ = w;
                    stagedHeight_ = h;
                    stagedDamages_.clear();
                    stagedFullDamage_ = true;
                }
                const bool swapRB = isPortalPixelSwapRB(info.format);
                const uint8_t *cropBase = srcBase + static_cast<size_t>(cropY) * stride +
                                          static_cast<size_t>(cropX) * 4;
                if (resized || !hasStagedFrame_ || droppedIntermediate || damages.empty() || stagedFullDamage_) {
                    for (int y = 0; y < h; ++y) {
                        svncCopyRowToBGRX(stagedPixels_.data() + static_cast<size_t>(y) * w * 4,
                                          cropBase + static_cast<size_t>(y) * stride, w, swapRB);
                    }
                    stagedFullDamage_ = true;
                    stagedDamages_.clear();
                } else {
                    for (const Rect &r : damages) {
                        int x1 = std::clamp(r.x, 0, w);
                        int y1 = std::clamp(r.y, 0, h);
                        int x2 = std::clamp(r.x + r.w, 0, w);
                        int y2 = std::clamp(r.y + r.h, 0, h);
                        if (x2 <= x1 || y2 <= y1) continue;
                        for (int y = y1; y < y2; ++y) {
                            svncCopyRowToBGRX(stagedPixels_.data() + (static_cast<size_t>(y) * w + x1) * 4,
                                              cropBase + static_cast<size_t>(y) * stride +
                                                  static_cast<size_t>(x1) * 4,
                                              x2 - x1, swapRB);
                        }
                        stagedDamages_.push_back(Rect{x1, y1, x2 - x1, y2 - y1});
                    }
                }
                hasStagedFrame_ = true;
                stagedDirty_ = true;
                hasInitialFrame_.store(true);
            }
        }

        if (mapped) munmap(mapped, mappedSize);
    }

    void applyStagedFrame(rfbScreenInfoPtr screen, std::vector<char> &pixels) {
        std::lock_guard<std::mutex> lock(frameMutex_);
        if (!stagedDirty_ || !hasStagedFrame_ || stagedWidth_ <= 0 || stagedHeight_ <= 0) return;
        const int w = stagedWidth_;
        const int h = stagedHeight_;
        const bool resized = (w != screen->width || h != screen->height);
        if (resized) {
            svncResizeFramebuffer(screen, pixels, w, h);
        }
        const size_t totalBytes = static_cast<size_t>(w) * h * 4;
        if (pixels.size() != totalBytes || stagedPixels_.size() != totalBytes) return;

        if (resized) {
            memcpy(pixels.data(), stagedPixels_.data(), totalBytes);
            rfbMarkRectAsModified(screen, 0, 0, w, h);
        } else if (stagedFullDamage_ || stagedDamages_.empty()) {
            svncDiffAndCopyRegion(screen, pixels, stagedPixels_.data(), w, h, 0, 0, w, h);
        } else {
            for (const Rect &r : stagedDamages_) {
                svncDiffAndCopyRegion(screen, pixels, stagedPixels_.data(), w, h,
                                      r.x, r.y, r.x + r.w, r.y + r.h);
            }
        }
        stagedDirty_ = false;
        stagedFullDamage_ = false;
        stagedDamages_.clear();
    }

    void applyStagedCursor(rfbScreenInfoPtr screen) {
        CursorSnapshot cur{};
        {
            std::lock_guard<std::mutex> lock(frameMutex_);
            if (!stagedCursor_.posDirty && !stagedCursor_.shapeDirty) return;
            cur = std::move(stagedCursor_);
            stagedCursor_.posDirty = false;
            stagedCursor_.shapeDirty = false;
        }
        if (cur.posDirty) {
            svncUpdateCursorPosition(screen, cur.x, cur.y);
        }
        if (cur.shapeDirty && cur.width > 0 && cur.height > 0 &&
            cur.width <= kSvncMaxCursorDimension && cur.height <= kSvncMaxCursorDimension &&
            cur.pixels.size() == static_cast<size_t>(cur.width) * cur.height * 4) {
            const bool swapRB = isPortalPixelSwapRB(cur.format);
            const bool hasAlpha = (cur.format == SPA_VIDEO_FORMAT_RGBA || cur.format == SPA_VIDEO_FORMAT_BGRA);
            svncSetCursorFromBytes(screen, cur.pixels.data(), cur.width, cur.height,
                                   cur.hotX, cur.hotY, swapRB, hasAlpha);
        }
    }

    static const pw_core_events kPwCoreEvents;
    static const pw_stream_events kPwStreamEvents;

    std::string stateDir_;
    std::string tokenPath_;
    std::string restoreToken_;
    std::string stashedLockRestoreToken_;
    bool viewOnly_ = false;
    bool pwInitialized_ = false;

    sd_bus *bus_ = nullptr;
    sd_bus_slot *callSlot_ = nullptr;
    sd_bus_slot *requestSlot_ = nullptr;
    sd_bus_slot *sessionClosedSlot_ = nullptr;
    sd_bus_slot *screenSaverSlot_ = nullptr;
    sd_bus_slot *gnomeScreenSaverSlot_ = nullptr;
    sd_bus_slot *clipOwnerSlot_ = nullptr;
    sd_bus_slot *clipTransferSlot_ = nullptr;
    PendingClipboardRead *pendingClipRead_ = nullptr;
    std::set<PendingClipboardWrite *> pendingClipWrites_;
    std::string senderSanitized_;
    std::string pendingSessionToken_;
    uint64_t tokenCounter_ = 0;

    uint32_t screenCastVer_ = 0;
    uint32_t remoteDesktopVer_ = 0;
    bool hasRemoteDesktop_ = false;
    bool hasClipboardPortal_ = false;
    bool clipboardEnabled_ = false;
    uint32_t cursorMode_ = kCursorEmbedded;
    SvncPortalLifecycle lifecycle_;
    std::string portalError_;

    std::string sessionHandle_;
    uint32_t pipewireNodeId_ = 0;
    int32_t streamLogicalW_ = 0;
    int32_t streamLogicalH_ = 0;
    uint32_t grantedDevices_ = 0;

    // PipeWire objects
    pw_thread_loop *pwLoop_ = nullptr;
    pw_context *pwContext_ = nullptr;
    pw_core *pwCore_ = nullptr;
    spa_hook pwCoreListener_{};
    pw_stream *pwStream_ = nullptr;
    spa_hook pwStreamListener_{};
    spa_video_info_raw pwVideoInfo_{};
    std::atomic<bool> pwStreaming_{false};
    std::atomic<bool> pwError_{false};
    std::atomic<bool> pwIdlePaused_{false};
    std::atomic<uint64_t> pwResumeDeadlineMs_{0};
    std::atomic<bool> hasClients_{false};
    std::atomic<bool> hasInitialFrame_{false};
    std::atomic<bool> needFullRefreshOnResume_{false};

    // Shared PipeWire -> RFB staging state
    mutable std::mutex frameMutex_;
    bool hasStagedFrame_ = false;
    bool stagedDirty_ = false;
    bool stagedFullDamage_ = false;
    int stagedWidth_ = 0;
    int stagedHeight_ = 0;
    std::vector<char> stagedPixels_;
    std::vector<Rect> stagedDamages_;
    CursorSnapshot stagedCursor_;

    // Input refcounts
    std::map<rfbKeySym, unsigned> keyOwners_;
    unsigned buttonOwners_[3]{};

    // Clipboard state
    int clipboardReadFd_ = -1;
    uint64_t clipboardReadGen_ = 0;
    uint64_t clipboardReadDeadline_ = 0;
    std::string clipboardReadBuf_;
    SvncPendingClipboard pendingClipboard_;
    std::string outboundClipboardText_;
};

const pw_core_events PortalBackend::kPwCoreEvents = [] {
    pw_core_events e{};
    e.version = PW_VERSION_CORE_EVENTS;
    e.error = PortalBackend::onPwCoreError;
    return e;
}();

const pw_stream_events PortalBackend::kPwStreamEvents = [] {
    pw_stream_events e{};
    e.version = PW_VERSION_STREAM_EVENTS;
    e.state_changed = PortalBackend::onPwStreamStateChanged;
    e.param_changed = PortalBackend::onPwParamChanged;
    e.process = PortalBackend::onPwProcess;
    return e;
}();

} // namespace

std::unique_ptr<DesktopBackend> createPortalBackend(const std::string &stateDir) {
    return std::make_unique<PortalBackend>(stateDir);
}
