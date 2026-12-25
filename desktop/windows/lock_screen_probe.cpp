// SPDX-License-Identifier: GPL-2.0-or-later
// Read-only Windows 10/11 console smoke test. No input, field values, screen
// capture, process elevation or changes to the active desktop.
#include "login_screen.h"

int observeLockScreen(const std::atomic<bool>& running) {
    DWORD session = 0;
    const DWORD console = WTSGetActiveConsoleSessionId();
    if (!ProcessIdToSessionId(GetCurrentProcessId(), &session) || !console || console == MAXDWORD) {
        std::fprintf(stderr, "lock.probe INCONCLUSIVE no active console available\n");
        return 2;
    }
    // SSH (Session 0) and RDP can query WTS but must not infer input focus on another desktop.
    if (session != console) {
        std::fprintf(stderr, "lock.probe INCONCLUSIVE observer_id=%lu console_id=%lu console=%s field=not-checked\n",
                     session, console, readSession(console).data());
        return 2;
    }
    const HRESULT init = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    ComPtr<IUIAutomation> ui;
    if (SUCCEEDED(init))
        CoCreateInstance(__uuidof(CUIAutomation), nullptr, CLSCTX_INPROC_SERVER, IID_PPV_ARGS(&ui));

    Label lastState, lastField;
    LockCycles cycles;
    bool sawPassword = false, sawPin = false;
    const auto start = GetTickCount64();
    while (running && GetTickCount64() - start < 90000 && WTSGetActiveConsoleSessionId() == session) {
        const auto [state, field] = observe([&] { return readSession(session); },
                                            [&] { return readFocus(session, ui.Get()); });
        cycles.record({state, field});
        sawPassword |= field == "password-label";
        sawPin |= field == "pin-label";
        if (state != lastState || field != lastField) {
            std::fprintf(stderr, "lock.probe elapsed_ms=%llu session=%s field=%s\n",
                         GetTickCount64() - start, state.data(), field.data());
            lastState = state;
            lastField = field;
        }
        Sleep(250);
    }
    ui.Reset();
    if (SUCCEEDED(init))
        CoUninitialize();
    std::fprintf(stderr, "lock.probe password_seen=%d pin_seen=%d\n", sawPassword, sawPin);
    std::fprintf(stderr, "lock.probe cycles=%u with_password_label=%u with_pin_label=%u\n",
                 cycles.completed, cycles.withPassword, cycles.withPin);
    if (WTSGetActiveConsoleSessionId() != session || !cycles.withPassword || !cycles.withPin) {
        std::fprintf(stderr, "lock.probe INCONCLUSIVE incomplete coverage or console changed\n");
        return 3;
    }
    std::fprintf(stderr, "lock.probe OBSERVED both labels present. Confirm sign-in choices. Account unverified.\n");
    return 0;
}

#ifndef SVNC_LOCK_SCREEN_PROBE
int main() {
    const std::atomic<bool> running{true};
    return observeLockScreen(running);
}
#endif
