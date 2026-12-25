// SPDX-License-Identifier: GPL-2.0-or-later
#pragma once

#include <string_view>

// Diagnostic labels only. No observation here establishes the selected Windows
// account or authorizes supplying a credential.
namespace lock_probe {
using Label = std::string_view;

constexpr Label sessionState(bool activeConsole, bool userPresent, unsigned long flags) {
    if (!activeConsole || flags > 1)
        return "unknown";
    if (!userPresent)
        return "no-user";
    // WTSINFOEX_LEVEL1 on the supported Windows 10+ targets.
    return flags == 0 ? "locked" : "unlocked";
}

struct Focus {
    bool edit, visible, enabled, focused, masked;
    constexpr bool protectedEdit() const {
        return edit && visible && enabled && focused && masked;
    }
};

constexpr Label protectedFieldLabel(std::wstring_view name) {
    if (name == L"PIN" || name == L"PIN \u7801" || name == L"PIN\u7801" || name == L"Windows Hello PIN")
        return "pin-label";
    if (name == L"Password" || name == L"\u5bc6\u7801" || name == L"\u5bc6\u78bc")
        return "password-label";
    return "protected-unknown";
}

struct Observation {
    Label state, field;
};

// Count each label only for an uninterrupted unlocked -> locked -> unlocked
// sequence. A login prompt already present at startup is not a lock cycle.
struct LockCycles {
    unsigned completed = 0, withPassword = 0, withPin = 0;

    void record(Observation sample) {
        if (sample.state == "locked" && started) {
            locked = true;
            password |= sample.field == "password-label";
            pin |= sample.field == "pin-label";
            return;
        }
        if (sample.state == "unlocked" && locked) {
            ++completed;
            withPassword += password;
            withPin += pin;
        }
        started = sample.state == "unlocked";
        locked = password = pin = false;
    }

private:
    bool started = false, locked = false, password = false, pin = false;
};

template<class ReadSession, class ReadFocus>
Observation observe(ReadSession readSession, ReadFocus readFocus) {
    const Label state = readSession();
    if (state != "locked")
        return {state, "not-checked"};
    const Label field = readFocus();
    // An unlock during the focus query invalidates the field, not the
    // current WTS state. Unknown and logged-out states still break the cycle.
    const Label after = readSession();
    return {after, after == state ? field : "changed"};
}
} // namespace lock_probe
