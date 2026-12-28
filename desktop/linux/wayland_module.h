// SPDX-License-Identifier: GPL-2.0-or-later
#pragma once

#include "backend.h"

extern "C" DesktopBackend *svncInitWayland(bool viewOnly, const std::string &stateDir,
                                          int &width, int &height, const char *&displayKind,
                                          std::string &error);
