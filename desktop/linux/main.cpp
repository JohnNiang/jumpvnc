// SPDX-License-Identifier: GPL-2.0-or-later
// Linux desktop adapter (X11 and Wayland). SSH, authorization, audit and file transfer belong to the Go Agent.
#include "backend.h"
#include "h264_bridge.h"
#include "wayland_helpers.h"
#include <algorithm>
#include <arpa/inet.h>
#include <climits>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <memory>
#include <string>
#include <sys/prctl.h>
#include <sys/stat.h>
#include <unistd.h>
#include <vector>

#if !defined(LIBVNCSERVER_HAVE_LIBJPEG) || !defined(LIBVNCSERVER_HAVE_LIBZ)
#error "LibVNCServer must support JPEG and zlib (Tight encoding / ExtendedClipboard)"
#endif

static volatile sig_atomic_t running = 1;
static void stop(int) { running = 0; }
static bool viewOnly;
static bool desktopAvailable = true;
static unsigned clientCount;
static std::unique_ptr<DesktopBackend> backend;

struct Options {
    int port = 0;
    pid_t parent = 0;
    std::string passwordFile;
};

static bool number(const char *text, unsigned limit, unsigned &value) {
    value = 0;
    if (!text || !*text) return false;
    for (; *text; ++text) {
        if (*text < '0' || *text > '9') return false;
        unsigned digit = *text - '0';
        if (value > (limit - digit) / 10) return false;
        value = value * 10 + digit;
    }
    return value != 0;
}

static bool options(int argc, char **argv, Options &out) {
    for (int i = 1; i < argc; ++i) {
        if (!strcmp(argv[i], "--view-only") && !viewOnly) viewOnly = true;
        else if (!strcmp(argv[i], "--listen") && !out.port && ++i < argc) {
            unsigned port;
            if (strncmp(argv[i], "127.0.0.1:", 10) || !number(argv[i] + 10, 65535, port)) return false;
            out.port = static_cast<int>(port);
        } else if (!strcmp(argv[i], "--password-file") && out.passwordFile.empty() && ++i < argc)
            out.passwordFile = argv[i];
        else if (!strcmp(argv[i], "--parent-pid") && !out.parent && ++i < argc) {
            unsigned pid;
            if (!number(argv[i], INT_MAX, pid)) return false;
            out.parent = static_cast<pid_t>(pid);
        } else return false;
    }
    return out.port && !out.passwordFile.empty();
}

static bool readPassword(const std::string &name, std::string &password) {
    int fd = open(name.c_str(), O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
    if (fd < 0) return false;
    struct stat st{};
    char data[11];
    bool valid = !fstat(fd, &st) && S_ISREG(st.st_mode) && !(st.st_mode & 0077) &&
                 st.st_size >= 1 && st.st_size <= 10;
    ssize_t size = valid ? read(fd, data, sizeof(data)) : -1;
    close(fd);
    if (!valid || size != st.st_size) return false;
    password.assign(data, size);
    if (!password.empty() && password.back() == '\n') {
        password.pop_back();
        if (!password.empty() && password.back() == '\r') password.pop_back();
    }
    if (password.empty() || password.size() > 8) return false;
    for (unsigned char c : password) if (c < 32 || c > 126) return false;
    return true;
}

static void releaseKeys(rfbClientPtr cl) {
    if (backend) backend->releaseKeys(cl);
}

static void disconnected(rfbClientPtr cl) {
    svncH264Reset(cl);
    releaseKeys(cl);
    delete static_cast<ClientInput *>(cl->clientData);
    cl->clientData = nullptr;
    if (clientCount) --clientCount;
}

static rfbNewClientAction connected(rfbClientPtr cl) {
    if (clientCount >= 16) return RFB_CLIENT_REFUSE;
    cl->clientData = new ClientInput;
    cl->clientGoneHook = disconnected;
    cl->viewOnly = viewOnly ? TRUE : FALSE;
    ++clientCount;
    return RFB_CLIENT_ACCEPT;
}

static void keyboard(rfbBool down, rfbKeySym sym, rfbClientPtr cl) {
    if (backend) backend->sendKey(down, sym, cl, desktopAvailable);
}

static void pointer(int mask, int x, int y, rfbClientPtr cl) {
    if (backend) backend->sendPointer(mask, x, y, cl, desktopAvailable);
}

static void receiveClipboard(char *data, int size, rfbClientPtr cl, bool unicode) {
    if (!backend || viewOnly || cl->viewOnly || size < 0 || static_cast<size_t>(size) > kClipboardLimit) return;
    if (unicode && size && data[size - 1] == '\0') --size;
    std::string received = unicode ? std::string(data, size) : svncLatin1ToUTF8(data, size);
    if (received.size() > kClipboardLimit || !svncValidUTF8(received)) return;
    // RFB viewers can normalize wire text to CRLF; Linux text convention is LF.
    std::string normalized;
    normalized.reserve(received.size());
    for (size_t i = 0; i < received.size(); ++i) {
        if (received[i] == '\r' && i + 1 < received.size() && received[i + 1] == '\n') continue;
        normalized += received[i];
    }
    backend->setClipboardText(normalized);
}

static void cutText(char *data, int size, rfbClientPtr cl) { receiveClipboard(data, size, cl, false); }
static void cutTextUTF8(char *data, int size, rfbClientPtr cl) { receiveClipboard(data, size, cl, true); }

static std::string parentDir(const std::string &path) {
    size_t slash = path.find_last_of('/');
    if (slash == std::string::npos) return {};
    if (slash == 0) return "/";
    return path.substr(0, slash);
}

static const char *displayKind = "x11";

static bool initDesktopBackend(bool isWayland, const std::string &stateDir,
                               int &width, int &height, std::string &error) {
    (void)stateDir;
    if (!isWayland) {
        displayKind = "x11";
        auto candidate = createX11Backend();
        if (!candidate->init(viewOnly, width, height, error)) {
            return false;
        }
        backend = std::move(candidate);
        return true;
    }

    const char *overrideMode = getenv("SVNC_WAYLAND_BACKEND");
    bool unknownMode = false;
    SvncWaylandBackendMode mode = svncParseWaylandBackendMode(overrideMode, &unknownMode);
    if (unknownMode) {
        fprintf(stderr, "wayland.backend: ignoring unknown SVNC_WAYLAND_BACKEND=%s\n", overrideMode);
    }

#ifdef SVNC_HAVE_WAYLAND
    constexpr bool haveDirect = true;
#else
    constexpr bool haveDirect = false;
#endif
#ifdef SVNC_HAVE_PORTAL
    constexpr bool havePortal = true;
#else
    constexpr bool havePortal = false;
#endif

    auto supportsDirect = []() -> bool {
#ifdef SVNC_HAVE_WAYLAND
        return waylandSupportsDirectCapture(viewOnly);
#else
        return false;
#endif
    };

    auto tryDirect = [&]() -> SvncWaylandInitAttempt {
        SvncWaylandInitAttempt attempt{};
#ifdef SVNC_HAVE_WAYLAND
        auto candidate = createWaylandBackend();
        int w = 0, h = 0;
        if (candidate->init(viewOnly, w, h, attempt.error)) {
            width = w;
            height = h;
            displayKind = "wayland";
            backend = std::move(candidate);
            attempt.ok = true;
            return attempt;
        }
        attempt.failure = candidate->initRejectedByUser()
                              ? SvncInitFailureKind::UserRejected
                              : SvncInitFailureKind::Technical;
        if (mode == SvncWaylandBackendMode::Auto && havePortal &&
            attempt.failure == SvncInitFailureKind::Technical) {
            fprintf(stderr, "wayland.fallback: native Wayland init failed (%s); trying Portal backend\n",
                    attempt.error.c_str());
        }
#else
        attempt.failure = SvncInitFailureKind::Technical;
        attempt.error = "Native Wayland support is not enabled in this build.";
#endif
        return attempt;
    };

    auto tryPortal = [&]() -> SvncWaylandInitAttempt {
        SvncWaylandInitAttempt attempt{};
#ifdef SVNC_HAVE_PORTAL
        auto candidate = createPortalBackend(stateDir);
        int w = 0, h = 0;
        if (candidate->init(viewOnly, w, h, attempt.error)) {
            width = w;
            height = h;
            displayKind = "wayland-portal";
            backend = std::move(candidate);
            attempt.ok = true;
            return attempt;
        }
        attempt.failure = SvncInitFailureKind::Technical;
#else
        attempt.failure = SvncInitFailureKind::Technical;
        attempt.error = "Portal/PipeWire support is not enabled in this build.";
#endif
        return attempt;
    };

    SvncSelectedWaylandBackend selected = svncSelectAndInitWaylandBackend(
        mode, haveDirect, havePortal, supportsDirect, tryDirect, tryPortal, error);
    return selected != SvncSelectedWaylandBackend::None && backend != nullptr;
}

int main(int argc, char **argv) {
    setvbuf(stdout, nullptr, _IONBF, 0);
    setvbuf(stderr, nullptr, _IONBF, 0);
    Options opts;
    if (!options(argc, argv, opts)) {
        fprintf(stderr, "Usage: svnc-desktop --listen 127.0.0.1:PORT --password-file PATH [--view-only] [--parent-pid PID]\n");
        return 1;
    }
    struct sigaction action{};
    action.sa_handler = stop;
    sigemptyset(&action.sa_mask);
    sigaction(SIGTERM, &action, nullptr);
    sigaction(SIGINT, &action, nullptr);
    signal(SIGPIPE, SIG_IGN);
    if (opts.parent && (prctl(PR_SET_PDEATHSIG, SIGTERM) || getppid() != opts.parent)) {
        fprintf(stderr, "Cannot monitor Agent parent process.\n");
        return 1;
    }
    std::string password;
    if (!readPassword(opts.passwordFile, password)) {
        fprintf(stderr, "Password must be a private regular file containing 1-8 printable ASCII bytes.\n");
        return 1;
    }

    const char *session = getenv("XDG_SESSION_TYPE");
    const char *waylandDisplay = getenv("WAYLAND_DISPLAY");
    const bool isWayland = (session && !strcmp(session, "wayland")) || (waylandDisplay && *waylandDisplay);
    int width = 0, height = 0;
    std::string initError;
    if (!initDesktopBackend(isWayland, parentDir(opts.passwordFile), width, height, initError)) {
        fprintf(stderr, "%s\n", initError.empty() ? "Failed to initialize desktop backend." : initError.c_str());
        backend.reset();
        return 2;
    }

    int rfbArgc = 1;
    char name[] = "svnc-desktop";
    char *rfbArgv[] = {name, nullptr};
    auto screen = rfbGetScreen(&rfbArgc, rfbArgv, width, height, 8, 3, 4);
    if (!screen) {
        backend->shutdown();
        backend.reset();
        return 3;
    }
    std::vector<char> pixels(static_cast<size_t>(width) * height * 4);
    backend->populateInitialFrame(pixels);
    screen->frameBuffer = pixels.data();
    svncApplyServerFormat(screen);
    screen->desktopName = backend->desktopName();
    screen->listenInterface = htonl(INADDR_LOOPBACK);
    screen->port = opts.port;
    screen->autoPort = FALSE;
#ifdef LIBVNCSERVER_IPv6
    screen->ipv6port = -1;
#endif
    screen->httpPort = -1;
    screen->httpDir = nullptr;
    screen->alwaysShared = TRUE;
    screen->permitFileTransfer = FALSE;
    // Distribution libraries may include optional TightVNC file-transfer extensions.
    // This process needs only core RFB; disable registered protocol extensions as well.
    auto extensions = rfbGetExtensionIterator();
    rfbReleaseExtensionIterator();
    rfbUnregisterProtocolExtension(extensions);
    char *passwords[] = {password.data(), nullptr};
    screen->authPasswdData = passwords;
    screen->passwordCheck = rfbCheckPasswordByList;
    screen->kbdAddEvent = keyboard;
    screen->kbdReleaseAllKeys = releaseKeys;
    screen->ptrAddEvent = pointer;
    screen->newClientHook = connected;
    screen->setXCutText = cutText;
    screen->setXCutTextUTF8 = cutTextUTF8;
    screen->deferUpdateTime = 5;
    screen->deferPtrUpdateTime = 0;
    screen->handleEventsEagerly = TRUE;
    screen->maxClientWait = 2000;
    rfbInitServer(screen);
    if (screen->listenSock == RFB_INVALID_SOCKET) {
        rfbScreenCleanup(screen);
        backend->shutdown();
        backend.reset();
        return 4;
    }
    printf("READY backend=libvncserver version=%s display=%s desktop=%dx%d listen=127.0.0.1:%d view_only=%d file_transfer=sftp\n",
        LIBVNCSERVER_PACKAGE_VERSION, displayKind,
        width, height, opts.port, static_cast<int>(viewOnly));

    uint64_t nextCapture = 0, nextCursor = 0;
    bool captureReady = backend->isAvailable();
    desktopAvailable = captureReady;
    unsigned activeAuthenticatedClients = 0;
    backend->onAuthenticatedClientsChanged(0, false);

    auto markUnavailableAndBlank = [&]() {
        auto cit = rfbGetClientIterator(screen);
        while (auto cl = rfbClientIteratorNext(cit)) releaseKeys(cl);
        rfbReleaseClientIterator(cit);
        std::fill(pixels.begin(), pixels.end(), 0);
        rfbMarkRectAsModified(screen, 0, 0, screen->width, screen->height);
        fprintf(stderr, "%s\n", backend->unavailableMessage());
        captureReady = false;
        desktopAvailable = false;
    };

    while (running && rfbIsActive(screen)) {
        if (!backend->processEvents(screen, pixels)) {
            fprintf(stderr, "Display server connection lost.\n");
            break;
        }
        if (backend->shouldCloseWaitingClients()) {
            fprintf(stderr, "%s\n", backend->unavailableMessage());
            auto cit = rfbGetClientIterator(screen);
            while (auto cl = rfbClientIteratorNext(cit)) {
                releaseKeys(cl);
                rfbCloseClient(cl);
            }
            rfbReleaseClientIterator(cit);
            std::fill(pixels.begin(), pixels.end(), 0);
            captureReady = false;
            desktopAvailable = false;
        } else if (!backend->isAvailable() && captureReady) {
            markUnavailableAndBlank();
        }
        uint64_t now = svncMonotonicMillis();
        unsigned readyClients = 0;
        bool newAuthenticated = false;
        auto it = rfbGetClientIterator(screen);
        while (auto cl = rfbClientIteratorNext(it)) {
            if (cl->sock == RFB_INVALID_SOCKET) continue;
            auto state = static_cast<ClientInput *>(cl->clientData);
            if (!state) continue;
            if (cl->state == rfbClientRec::RFB_NORMAL) {
                ++readyClients;
                if (!state->authenticated) {
                    state->authenticated = true;
                    newAuthenticated = true;
                }
            } else if (now - state->created > 10000) {
                rfbCloseClient(cl);
            }
        }
        rfbReleaseClientIterator(it);
        if (readyClients != activeAuthenticatedClients || newAuthenticated) {
            activeAuthenticatedClients = readyClients;
            backend->onAuthenticatedClientsChanged(readyClients, newAuthenticated);
        }
        if (activeAuthenticatedClients > 0 && now >= nextCapture) {
            nextCapture = now + (captureReady ? 33 : 250);
            bool available = backend->capture(screen, pixels);
            if (!available && captureReady) {
                markUnavailableAndBlank();
            } else if (available && !captureReady) {
                fprintf(stderr, "capture.recovered: desktop capture active\n");
                captureReady = true;
                desktopAvailable = true;
            }
        }
        if (activeAuthenticatedClients > 0 && now >= nextCursor) {
            nextCursor = now + 33;
            backend->pollCursor(screen);
        }
        rfbProcessEvents(screen, (activeAuthenticatedClients > 0 || screen->clientHead) ? 1000 : 25000); // A single owner for display APIs, LibVNCServer and framebuffer memory.
    }
    rfbShutdownServer(screen, TRUE);
    rfbScreenCleanup(screen);
    backend->shutdown();
    backend.reset();
    return 0;
}
