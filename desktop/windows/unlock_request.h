// SPDX-License-Identifier: GPL-2.0-or-later
#pragma once
#include <array>
#include <cstdint>
#include <cstring>
#include <string_view>

namespace console_unlock {
enum Operation : unsigned char { Supported = 1, Locked, Account, Unlock, Lock };
using Token = std::array<unsigned char, 16>;
constexpr size_t maxFrame = 1 + Token{}.size() + 2 * (4 + 1024);

// Give the ordinary wake key a chance to reveal the sign-in field first.
constexpr bool needsSecureAttention(std::string_view field, uint64_t elapsedMs, bool sent) {
    return !sent && elapsedMs >= 400 && field == "no-focused-protected-edit";
}

// One message per pipe instance. Strings borrow the buffer, which is wiped
// immediately after processing. The opaque token belongs to one SSH channel.
struct Request {
    unsigned char op = 0;
    Token token{};
    std::string_view account, password;

    bool parse(const unsigned char* bytes, size_t size) {
        if (size < 1 + token.size() || size > maxFrame)
            return false;
        op = bytes[0];
        if (op < Supported || op > Lock)
            return false;
        std::memcpy(token.data(), bytes + 1, token.size());
        size_t pos = 1 + token.size();
        auto field = [&](std::string_view& out) {
            if (size - pos < 4)
                return false;
            const unsigned char* p = bytes + pos;
            uint32_t n = uint32_t(p[0]) << 24 | uint32_t(p[1]) << 16 | uint32_t(p[2]) << 8 | p[3];
            pos += 4;
            if (!n || n > 1024 || n > size - pos || std::memchr(bytes + pos, 0, n))
                return false;
            out = {reinterpret_cast<const char*>(bytes + pos), n};
            pos += n;
            return true;
        };
        if ((op == Account || op == Unlock) && !field(account))
            return false;
        if (op == Unlock && !field(password))
            return false;
        return pos == size;
    }
};

struct Ownership {
    Token token{};
    int64_t logon = 0;
    bool matches(const Token& requester, int64_t current, bool unlocked) const {
        return unlocked && logon != 0 && current == logon && requester == token;
    }
};
} // namespace console_unlock
