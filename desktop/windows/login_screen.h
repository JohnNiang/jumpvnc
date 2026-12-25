// SPDX-License-Identifier: GPL-2.0-or-later
#pragma once
// Read-only Winlogon checks shared by the service worker and the diagnostic probe.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <wtsapi32.h>
// WIN32_LEAN_AND_MEAN omits the COM declarations required by the Windows SDK's UIAutomationCore.h.
#include <ole2.h>
#include <uiautomation.h>
#include <wrl/client.h>
#include <atomic>
#include <cstdio>
#include <cwchar>
#include <string>
#include "lock_screen_probe.h"

using Microsoft::WRL::ComPtr;
using namespace lock_probe;

static Label readSession(DWORD session, const wchar_t* account = nullptr, LONGLONG* logonTime = nullptr) {
    LPWSTR buffer = nullptr;
    DWORD size = 0;
    if (!WTSQuerySessionInformationW(WTS_CURRENT_SERVER_HANDLE, session, WTSSessionInfoEx, &buffer, &size))
        return "unknown";
    const auto* info = reinterpret_cast<const WTSINFOEXW*>(buffer);
    Label state = "unknown";
    if (info && size >= sizeof(*info) && info->Level == 1) {
        const auto& row = info->Data.WTSInfoExLevel1;
        if (logonTime)
            *logonTime = row.LogonTime.QuadPart;
        state = sessionState((!account || !_wcsicmp(row.UserName, account)) &&
                             row.SessionId == session && row.SessionState == WTSActive &&
                             WTSGetActiveConsoleSessionId() == session,
                             row.UserName[0] != 0, row.SessionFlags);
    }
    WTSFreeMemory(buffer);
    return state;
}

static bool isLogonDesktop(HDESK desktop) {
    wchar_t name[64]{};
    DWORD bytes = 0;
    return desktop && GetUserObjectInformationW(desktop, UOI_NAME, name, sizeof(name), &bytes) &&
           !_wcsicmp(name, L"Winlogon");
}

static Label desktopState() {
    HDESK input = OpenInputDesktop(0, FALSE, DESKTOP_READOBJECTS);
    if (!input)
        return "input-desktop-unavailable";
    const bool logon = isLogonDesktop(input);
    CloseDesktop(input);
    if (!logon)
        return "input-not-winlogon";
    return isLogonDesktop(GetThreadDesktop(GetCurrentThreadId())) ? "winlogon" : "thread-not-winlogon";
}

static bool isLogonUI(int pid, DWORD session) {
    DWORD owner = 0;
    if (pid <= 0 || !ProcessIdToSessionId(pid, &owner) || owner != session)
        return false;
    wchar_t system[MAX_PATH]{}, image[MAX_PATH]{};
    UINT count = GetSystemDirectoryW(system, MAX_PATH);
    if (!count || count >= MAX_PATH)
        return false;
    HANDLE process = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, FALSE, pid);
    if (!process)
        return false;
    DWORD length = MAX_PATH;
    const bool ok = QueryFullProcessImageNameW(process, 0, image, &length);
    CloseHandle(process);
    return ok && !_wcsicmp(image, (std::wstring(system) + L"\\LogonUI.exe").c_str());
}

static Label readFocus(DWORD session, IUIAutomation* ui, ComPtr<IUIAutomationElement>* confirmed = nullptr) {
    const auto desktop = desktopState();
    if (desktop != "winlogon")
        return desktop;
    ComPtr<IUIAutomationElement> element;
    if (!ui || FAILED(ui->GetFocusedElement(&element)) || !element)
        return "focus-unavailable";
    int pid = 0;
    if (FAILED(element->get_CurrentProcessId(&pid)) || !isLogonUI(pid, session))
        return "not-confirmed-logon-ui";

    CONTROLTYPEID type = 0;
    BOOL hidden = TRUE, enabled = FALSE, focused = FALSE, masked = FALSE;
    if (FAILED(element->get_CurrentControlType(&type)) || FAILED(element->get_CurrentIsEnabled(&enabled)) ||
        FAILED(element->get_CurrentIsOffscreen(&hidden)) || FAILED(element->get_CurrentHasKeyboardFocus(&focused)) ||
        FAILED(element->get_CurrentIsPassword(&masked)))
        return "properties-unavailable";
    const Focus focus{type == UIA_EditControlTypeId, !hidden, !!enabled, !!focused, !!masked};
    if (!focus.protectedEdit())
        return "no-focused-protected-edit";

    // Compare only the accessible label. Never request the field's Value or Text.
    BSTR name = nullptr;
    const HRESULT hr = element->get_CurrentName(&name);
    const Label label = SUCCEEDED(hr) && name ? protectedFieldLabel({name, SysStringLen(name)}) : "protected-unknown";
    SysFreeString(name);
    ComPtr<IUIAutomationElement> again;
    BOOL same = FALSE;
    if (FAILED(ui->GetFocusedElement(&again)) || !again ||
        FAILED(ui->CompareElements(element.Get(), again.Get(), &same)) || !same || desktopState() != "winlogon")
        return "changed";
    if (confirmed && label == "password-label")
        *confirmed = element;
    return label;
}
