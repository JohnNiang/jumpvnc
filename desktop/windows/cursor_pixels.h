// SPDX-License-Identifier: GPL-2.0-or-later
#pragma once
#include <algorithm>
#include <vector>

enum class CursorPresentation { Unknown = 0, Separate = 1, Embedded = 2, Hidden = 3 };

inline CursorPresentation classifyCursor(bool systemVisible, bool capturedInFrame) {
    if (!systemVisible) return CursorPresentation::Hidden;
    return capturedInFrame ? CursorPresentation::Embedded : CursorPresentation::Separate;
}

inline void recoverCursorPixels(unsigned char* black, const unsigned char* white,
                                unsigned char* alpha, char* mask, int width, int height) {
    std::vector<int> inverted;
    for (int i = 0; i < width * height; ++i) {
        int difference = 0;
        for (int c = 0; c < 3; ++c) difference += (int)white[i * 4 + c] - black[i * 4 + c];
        // Windows XOR pixels draw white on black and black on white. RFB
        // cannot invert the background, so use a black stroke with a white rim.
        if (difference == -3 * 255) {
            inverted.push_back(i);
            std::fill_n(black + i * 4, 3, 0);
        }
        const int a = std::clamp(255 - (difference + 1) / 3, 0, 255);
        alpha[i] = (unsigned char)a;
        for (int c = 0; c < 3; ++c)
            black[i * 4 + c] = a ? (unsigned char)(std::min)(255, (black[i * 4 + c] * 255 + a / 2) / a) : 0;
        mask[i] = a >= 128 ? 'x' : ' ';
    }
    auto outline = [&](int i) {
        if (alpha[i] != 0) return;
        std::fill_n(black + i * 4, 3, 255);
        alpha[i] = 255;
        mask[i] = 'x';
    };
    for (int i : inverted) {
        if (i % width > 0) outline(i - 1);
        if (i % width + 1 < width) outline(i + 1);
        if (i >= width) outline(i - width);
        if (i + width < width * height) outline(i + width);
    }
}
