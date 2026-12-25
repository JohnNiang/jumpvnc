// SPDX-License-Identifier: GPL-2.0-or-later
#include "login_screen.h"
#include "console_unlock.h"
#include "unlock_request.h"
#include <sddl.h>
#include <thread>

namespace {
using namespace console_unlock;

bool alive(HANDLE pipe) {
    DWORD waiting = 0;
    return PeekNamedPipe(pipe, nullptr, 0, nullptr, &waiting, nullptr) && waiting == 0;
}

// WTS identifies the owner of the *session*. LogonUI can also be showing
// another account. Require a visible matching heading in the focused form,
// never a name in the account picker or a text field.
bool accountHeading(IUIAutomation* ui, IUIAutomationElement* edit, const wchar_t* account) {
    ComPtr<IUIAutomationTreeWalker> walker;
    int pid = 0;
    if (FAILED(ui->get_ControlViewWalker(&walker)) || !walker || FAILED(edit->get_CurrentProcessId(&pid)))
        return false;
    ComPtr<IUIAutomationElement> node = edit;
    for (int depth = 0; depth < 9; ++depth) {
        ComPtr<IUIAutomationElement> parent, item;
        int owner = 0;
        if (FAILED(walker->GetParentElement(node.Get(), &parent)) || !parent ||
            FAILED(parent->get_CurrentProcessId(&owner)) || owner != pid ||
            FAILED(walker->GetFirstChildElement(parent.Get(), &item)))
            return false;
        for (int i = 0; item && i < 40; ++i) {
            CONTROLTYPEID type = 0;
            BOOL hidden = TRUE;
            if (SUCCEEDED(item->get_CurrentControlType(&type)) && type == UIA_TextControlTypeId &&
                SUCCEEDED(item->get_CurrentIsOffscreen(&hidden)) && !hidden &&
                SUCCEEDED(item->get_CurrentProcessId(&owner)) && owner == pid) {
                BSTR name = nullptr;
                const bool match = SUCCEEDED(item->get_CurrentName(&name)) && name &&
                                   SysStringLen(name) == wcslen(account) && !_wcsicmp(account, name);
                SysFreeString(name);
                if (match)
                    return true;
            }
            ComPtr<IUIAutomationElement> next;
            if (FAILED(walker->GetNextSiblingElement(item.Get(), &next)))
                return false;
            item = std::move(next);
        }
        node = std::move(parent);
    }
    return false;
}

// Never send a password as global keystrokes. Only a non-printable wake
// key and the final confirmation use the regular console input path.
bool tap(WORD key) {
    for (int mod : {VK_SHIFT, VK_CONTROL, VK_MENU, VK_LWIN, VK_RWIN})
        if (GetAsyncKeyState(mod) & 0x8000)
            return false;
    INPUT events[2]{};
    events[0].type = events[1].type = INPUT_KEYBOARD;
    events[0].ki.wVk = events[1].ki.wVk = key;
    events[1].ki.dwFlags = KEYEVENTF_KEYUP;
    return SendInput(2, events, sizeof(INPUT)) == 2;
}

// Fixed stage names only. Never log request data or UI Automation values.
bool unlockStopped(const char* stage) {
    std::fprintf(stderr, "console.unlock_stopped stage=%s\n", stage);
    return false;
}

bool unlock(HANDLE pipe, DWORD session, HANDLE sasRequest, IUIAutomation* ui, const wchar_t* account,
            LONGLONG logon, std::string_view password) {
    const auto start = GetTickCount64();
    auto stillLocked = [&] {
        LONGLONG current = 0;
        return alive(pipe) && readSession(session, account, &current) == "locked" && current == logon &&
               desktopState() == "winlogon" && GetTickCount64() - start < 3500;
    };
    if (!ui || !stillLocked())
        return unlockStopped("session");
    ComPtr<IUIAutomationElement> edit;
    auto field = readFocus(session, ui, &edit);
    if (field == "no-focused-protected-edit" && stillLocked()) {
        if (!tap(VK_UP))
            return unlockStopped("wake");
        const auto wake = GetTickCount64();
        bool sasSent = false;
        while (GetTickCount64() - start < 2200 && stillLocked()) {
            Sleep(100);
            field = readFocus(session, ui, &edit);
            if (field == "password-label" || field == "pin-label" || field == "protected-unknown")
                break;
            // Same service event as the Viewer's Ctrl+Alt+Del. A signaled
            // event never substitutes for checking the resulting form.
            if (needsSecureAttention(field, GetTickCount64() - wake, sasSent)) {
                if (!sasRequest || !stillLocked() || !SetEvent(sasRequest))
                    return unlockStopped("secure_attention");
                sasSent = true;
            }
        }
    }
    if (field != "password-label" || !edit || !stillLocked())
        return unlockStopped("sign_in_field");
    if (!accountHeading(ui, edit.Get(), account))
        return unlockStopped("account_heading");
    ComPtr<IUIAutomationValuePattern> value;
    BOOL readOnly = TRUE;
    if (FAILED(edit->GetCurrentPatternAs(UIA_ValuePatternId, IID_PPV_ARGS(&value))) || !value ||
        FAILED(value->get_CurrentIsReadOnly(&readOnly)) || readOnly)
        return unlockStopped("field_support");
    auto sameField = [&] {
        ComPtr<IUIAutomationElement> current;
        BOOL same = FALSE;
        return readFocus(session, ui, &current) == "password-label" && current &&
               SUCCEEDED(ui->CompareElements(edit.Get(), current.Get(), &same)) && same && stillLocked();
    };
    if (!sameField())
        return unlockStopped("focus");
    const int length = static_cast<int>(password.size());
    const int n = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, password.data(), length, nullptr, 0);
    BSTR secret = n > 0 ? SysAllocStringLen(nullptr, n) : nullptr;
    if (!secret)
        return unlockStopped("prepare");
    const bool filled = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, password.data(), length, secret, n) == n &&
                        value->SetValue(secret) == S_OK;
    SecureZeroMemory(secret, n * sizeof(wchar_t));
    SysFreeString(secret);
    if (!filled)
        return unlockStopped("field_write");
    if (!sameField() || !accountHeading(ui, edit.Get(), account) || !sameField() || !tap(VK_RETURN)) {
        BSTR empty = SysAllocString(L"");
        value->SetValue(empty);
        SysFreeString(empty);
        return unlockStopped("submit");
    }
    // The OS verifies the password. A successful UI call is not an unlock.
    for (int i = 0; i < 38 && alive(pipe); ++i) {
        Sleep(100);
        LONGLONG current = 0;
        auto state = readSession(session, account, &current);
        if (current != logon || state == "unknown")
            break;
        if (state == "unlocked")
            return true;
    }
    return unlockStopped("confirmation");
}

bool relock(HANDLE pipe, DWORD session, LONGLONG logon) {
    // Use a fresh thread: the UI Automation thread stays on Winlogon.
    bool requested = false;
    std::thread worker([&] {
        HDESK input = OpenInputDesktop(0, FALSE, DESKTOP_READOBJECTS | DESKTOP_WRITEOBJECTS |
                                                    DESKTOP_CREATEWINDOW);
        if (!input)
            return;
        HDESK previous = GetThreadDesktop(GetCurrentThreadId());
        wchar_t name[64]{};
        DWORD bytes = 0;
        if (GetUserObjectInformationW(input, UOI_NAME, name, sizeof(name), &bytes) &&
            !_wcsicmp(name, L"Default") && SetThreadDesktop(input)) {
            LONGLONG current = 0;
            requested = readSession(session, nullptr, &current) == "unlocked" && current == logon &&
                        alive(pipe) && LockWorkStation();
            SetThreadDesktop(previous);
        }
        CloseDesktop(input);
    });
    worker.join();
    for (int i = 0; requested && i < 12; ++i) {
        LONGLONG current = 0;
        if (readSession(session, nullptr, &current) == "locked" && current == logon)
            return true;
        Sleep(100);
    }
    return false;
}

bool handle(HANDLE pipe, DWORD session, HANDLE sasRequest, IUIAutomation* ui, const Request& request, Ownership& owner) {
    wchar_t user[1025]{};
    if (!request.account.empty() &&
        !MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, request.account.data(),
                             static_cast<int>(request.account.size()), user, 1024))
        return false;
    const wchar_t* account = !wcsncmp(user, L".\\", 2) ? user + 2 : user;
    LONGLONG logon = 0;
    const auto state = readSession(session, *account ? account : nullptr, &logon);
    if (state != "unlocked" && state != "locked")
        return false;
    if (state == "locked")
        owner = {};
    switch (request.op) {
    case Supported:
        return ui != nullptr;
    case Locked:
        return state == "locked" && desktopState() == "winlogon";
    case Account:
        return *account != 0;
    case Unlock:
        if (*account && logon && state == "locked" &&
            unlock(pipe, session, sasRequest, ui, account, logon, request.password)) {
            owner = {request.token, logon};
            return true;
        }
        return false;
    case Lock:
        if (owner.matches(request.token, logon, state == "unlocked")) {
            owner = {};
            return relock(pipe, session, logon);
        }
    }
    return false;
}
} // namespace

void serveConsoleUnlock(DWORD session, DWORD parentPid, const std::wstring& sasEvent,
                        HANDLE sasRequest, const std::atomic<bool>& running) {
    if (sasEvent.rfind(L"Global\\JumpVNC-SAS-", 0) != 0)
        return;
    const auto path = L"\\\\.\\pipe\\" + sasEvent.substr(7) + L"-unlock";
    PSECURITY_DESCRIPTOR sd = nullptr;
    if (!ConvertStringSecurityDescriptorToSecurityDescriptorW(L"D:P(A;;GA;;;SY)", SDDL_REVISION_1, &sd, nullptr))
        return;
    SECURITY_ATTRIBUTES sa{sizeof(sa), sd, FALSE};
    HANDLE pipe = CreateNamedPipeW(path.c_str(), PIPE_ACCESS_DUPLEX | FILE_FLAG_FIRST_PIPE_INSTANCE,
                                   PIPE_TYPE_MESSAGE | PIPE_READMODE_MESSAGE | PIPE_REJECT_REMOTE_CLIENTS |
                                       PIPE_NOWAIT,
                                   1, 16, maxFrame, 0, &sa);
    LocalFree(sd);
    if (pipe == INVALID_HANDLE_VALUE)
        return;
    const HRESULT init = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    ComPtr<IUIAutomation> ui;
    if (SUCCEEDED(init))
        CoCreateInstance(__uuidof(CUIAutomation), nullptr, CLSCTX_INPROC_SERVER, IID_PPV_ARGS(&ui));
    Ownership owner;
    ULONGLONG nextCheck = 0;
    while (running && WTSGetActiveConsoleSessionId() == session) {
        if (owner.logon && GetTickCount64() >= nextCheck) {
            LONGLONG current = 0;
            if (readSession(session, nullptr, &current) != "unlocked" || current != owner.logon)
                owner = {};
            nextCheck = GetTickCount64() + 250;
        }
        // Nonblocking ConnectNamedPipe first enters listening state. The
        // subsequent ERROR_PIPE_CONNECTED is the established instance.
        const DWORD status = ConnectNamedPipe(pipe, nullptr) ? ERROR_SUCCESS : GetLastError();
        if (status != ERROR_PIPE_CONNECTED) {
            if (status == ERROR_NO_DATA)
                DisconnectNamedPipe(pipe);
            Sleep(40);
            continue;
        }
        ULONG client = 0;
        if (GetNamedPipeClientProcessId(pipe, &client) && client == parentPid) {
            unsigned char frame[maxFrame]{};
            DWORD size = 0;
            for (int i = 0; i < 50 && running; ++i) {
                if (ReadFile(pipe, frame, sizeof(frame), &size, nullptr)) {
                    Request request;
                    const BYTE reply = request.parse(frame, size) &&
                                       handle(pipe, session, sasRequest, ui.Get(), request, owner);
                    SecureZeroMemory(frame, sizeof(frame));
                    DWORD sent = 0;
                    if (WriteFile(pipe, &reply, 1, &sent, nullptr) && sent == 1)
                        FlushFileBuffers(pipe);
                    break;
                }
                if (GetLastError() != ERROR_NO_DATA)
                    break;
                Sleep(10);
            }
            SecureZeroMemory(frame, sizeof(frame));
        }
        DisconnectNamedPipe(pipe);
    }
    ui.Reset();
    if (SUCCEEDED(init))
        CoUninitialize();
    CloseHandle(pipe);
}
