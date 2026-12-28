// SPDX-License-Identifier: GPL-2.0-or-later
#include "wayland_module.h"
#include "wayland_helpers.h"
#include <cstdio>
#include <cstdlib>

extern "C" DesktopBackend *svncInitWayland(bool viewOnly, const std::string &stateDir,
                                          int &width, int &height, const char *&displayKind,
                                          std::string &error) {
    const char *overrideMode = getenv("SVNC_WAYLAND_BACKEND");
    bool unknownMode = false;
    auto mode = svncParseWaylandBackendMode(overrideMode, &unknownMode);
    if (unknownMode) {
        fprintf(stderr, "wayland.backend: ignoring unknown SVNC_WAYLAND_BACKEND=%s\n", overrideMode);
    }

    std::unique_ptr<DesktopBackend> backend;
    auto start = [&](std::unique_ptr<DesktopBackend> candidate, const char *kind) {
        SvncWaylandInitAttempt attempt;
        attempt.ok = candidate->init(viewOnly, width, height, attempt.error);
        if (attempt.ok) {
            displayKind = kind;
            backend = std::move(candidate);
        }
        return attempt;
    };

#ifdef SVNC_HAVE_PORTAL
    constexpr bool havePortal = true;
    auto tryPortal = [&] { return start(createPortalBackend(stateDir), "wayland-portal"); };
#else
    (void)stateDir;
    constexpr bool havePortal = false;
    auto tryPortal = [] { return SvncWaylandInitAttempt{}; };
#endif
#ifdef SVNC_HAVE_WAYLAND
    constexpr bool haveDirect = true;
    auto supportsDirect = [&] { return waylandSupportsDirectCapture(viewOnly); };
    auto tryDirect = [&] {
        auto attempt = start(createWaylandBackend(), "wayland");
        if (!attempt.ok && mode == SvncWaylandBackendMode::Auto && havePortal) {
            fprintf(stderr, "wayland.fallback: native Wayland init failed (%s); trying Portal backend\n",
                    attempt.error.c_str());
        }
        return attempt;
    };
#else
    constexpr bool haveDirect = false;
    auto supportsDirect = [] { return false; };
    auto tryDirect = [] { return SvncWaylandInitAttempt{}; };
#endif
    svncSelectAndInitWaylandBackend(mode, haveDirect, havePortal, supportsDirect, tryDirect, tryPortal, error);
    return backend.release();
}
