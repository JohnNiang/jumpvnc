// SPDX-License-Identifier: GPL-2.0-or-later
#pragma once
#include <atomic>
#include <string>

void serveConsoleUnlock(DWORD session, DWORD parentPid, const std::wstring& sasEvent,
                        HANDLE sasRequest, const std::atomic<bool>& running);
