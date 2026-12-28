// SPDX-License-Identifier: GPL-2.0-or-later
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <winsock2.h>
#include <windows.h>
#include <audioclient.h>
#include <mmdeviceapi.h>
#include <wrl/client.h>
#include <atomic>
#include <chrono>
#include <cstdio>
#include <map>
#include <mutex>
#include <string>
#include <thread>
#include <vector>
#include "system_audio.h"

using Microsoft::WRL::ComPtr;
namespace {
constexpr DWORD rate = 44100;
constexpr size_t stride = 4; // Signed 16-bit little-endian stereo, QEMU Audio's default.
struct Peer {
    bool formatOK = true, requested = false, started = false;
};
std::map<rfbClientPtr, Peer> peers;

class Loopback {
    std::thread worker;
    std::atomic<bool> stopping{false};
    std::mutex mutex;
    std::vector<char> pending;
    HRESULT status = S_FALSE;

    HRESULT capture() {
        ComPtr<IMMDeviceEnumerator> devices;
        HRESULT hr = CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL, IID_PPV_ARGS(&devices));
        if (FAILED(hr)) return hr;
        std::wstring currentID;
        ComPtr<IAudioClient> audio;
        ComPtr<IAudioCaptureClient> input;
        ULONGLONG nextDeviceCheck = 0;
        while (!stopping.load()) {
            if (GetTickCount64() >= nextDeviceCheck) {
                nextDeviceCheck = GetTickCount64() + 1000;
                ComPtr<IMMDevice> endpoint;
                hr = devices->GetDefaultAudioEndpoint(eRender, eConsole, &endpoint);
                if (FAILED(hr)) return hr;
                LPWSTR rawID = nullptr;
                hr = endpoint->GetId(&rawID);
                if (FAILED(hr)) return hr;
                std::wstring id(rawID);
                CoTaskMemFree(rawID);
                if (id != currentID) {
                    if (audio) audio->Stop();
                    input.Reset();
                    audio.Reset();
                    hr = endpoint->Activate(__uuidof(IAudioClient), CLSCTX_ALL, nullptr,
                                            reinterpret_cast<void **>(audio.GetAddressOf()));
                    if (FAILED(hr)) return hr;
                    WAVEFORMATEX format{WAVE_FORMAT_PCM, 2, rate, rate * stride, stride, 16, 0};
                    hr = audio->Initialize(AUDCLNT_SHAREMODE_SHARED, AUDCLNT_STREAMFLAGS_LOOPBACK |
                        AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM | AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY,
                        1000000, 0, &format, nullptr);
                    if (FAILED(hr)) return hr;
                    hr = audio->GetService(IID_PPV_ARGS(&input));
                    if (FAILED(hr)) return hr;
                    hr = audio->Start();
                    if (FAILED(hr)) return hr;
                    currentID = id;
                    std::lock_guard<std::mutex> lock(mutex);
                    pending.clear();
                    status = S_OK;
                }
            }
            BYTE *samples = nullptr;
            UINT32 frames = 0;
            DWORD flags = 0;
            hr = input->GetBuffer(&samples, &frames, &flags, nullptr, nullptr);
            if (hr == AUDCLNT_E_DEVICE_INVALIDATED) {
                currentID.clear();
                nextDeviceCheck = 0;
                std::this_thread::sleep_for(std::chrono::milliseconds(50));
                continue;
            }
            if (FAILED(hr)) return hr;
            if (hr == AUDCLNT_S_BUFFER_EMPTY) {
                std::this_thread::sleep_for(std::chrono::milliseconds(8));
                continue;
            }
            const size_t bytes = size_t(frames) * stride;
            {
                // Drop stale sound if a frame encode or network write holds the desktop loop up.
                constexpr size_t limit = rate * stride / 5;
                std::lock_guard<std::mutex> lock(mutex);
                if (pending.size() + bytes > limit) pending.clear();
                if (bytes && bytes <= limit) {
                    if (flags & AUDCLNT_BUFFERFLAGS_SILENT) pending.insert(pending.end(), bytes, 0);
                    else pending.insert(pending.end(), samples, samples + bytes);
                }
            }
            hr = input->ReleaseBuffer(frames);
            if (FAILED(hr)) return hr;
        }
        return S_OK;
    }
public:
    ~Loopback() { stop(); }
    void start() {
        if (worker.joinable()) return;
        stopping = false;
        worker = std::thread([this] {
            HRESULT hr = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
            if (SUCCEEDED(hr)) {
                hr = capture();
                CoUninitialize();
            }
            if (FAILED(hr)) {
                fprintf(stderr, "audio.loopback_failed hresult=0x%08lx\n", static_cast<unsigned long>(hr));
                std::lock_guard<std::mutex> lock(mutex);
                status = hr;
                pending.clear();
            }
        });
    }
    void stop() {
        if (!worker.joinable()) return;
        stopping = true;
        worker.join();
        pending.clear();
        status = S_FALSE;
    }
    HRESULT take(std::vector<char> &samples) {
        std::lock_guard<std::mutex> lock(mutex);
        samples.swap(pending);
        return status;
    }
} loopback;

bool writeTo(rfbClientPtr cl, const void *data, size_t size) {
    if (rfbWriteExact(cl, static_cast<const char *>(data), static_cast<int>(size)) > 0) return true;
    rfbCloseClient(cl);
    return false;
}

bool notify(rfbClientPtr cl, bool started) {
    const unsigned char bytes[]{255, 1, 0, static_cast<unsigned char>(started)};
    return writeTo(cl, bytes, sizeof(bytes));
}
}

void svncAudioOffer(rfbClientPtr cl, rfbBool offered) {
    if (!offered || svncScreenOnly(cl)) { peers.erase(cl); return; }
    if (!peers.emplace(cl, Peer{}).second) return;
    // An empty framebuffer rectangle acknowledges the negotiated QEMU Audio pseudo-encoding (-259).
    const unsigned char ack[]{0,0,0,1, 0,0,0,0,0,0,0,0, 0xff,0xff,0xfe,0xfd};
    writeTo(cl, ack, sizeof(ack));
}

void svncAudioForget(rfbClientPtr cl) { peers.erase(cl); }

void svncAudioControl(rfbClientPtr cl) {
    unsigned char command[3];
    auto found = peers.find(cl);
    if (found == peers.end() || rfbReadExact(cl, reinterpret_cast<char *>(command), 3) <= 0 ||
        command[0] != 1 || command[1] != 0 || command[2] > 2) {
        rfbCloseClient(cl);
        return;
    }
    auto &peer = found->second;
    if (command[2] == 2) {
        unsigned char format[6];
        if (rfbReadExact(cl, reinterpret_cast<char *>(format), sizeof(format)) <= 0) { rfbCloseClient(cl); return; }
        peer.formatOK = format[0] == 3 && format[1] == 2 && format[2] == 0 && format[3] == 0 &&
                        format[4] == (rate >> 8) && format[5] == (rate & 255);
    }
    if (command[2] == 0 && peer.formatOK) peer.requested = true;
    if (command[2] == 1 || !peer.formatOK) {
        peer.requested = peer.started = false;
        notify(cl, false);
    }
}

void svncAudioPoll(rfbScreenInfoPtr screen) {
    static ULONGLONG nextPoll = 0;
    const auto now = GetTickCount64();
    if (now < nextPoll) return;
    nextPoll = now + 15;
    bool wanted = false;
    for (const auto &entry : peers) wanted |= entry.second.requested;
    if (!wanted) { loopback.stop(); return; }
    // Audio belongs to the interactive desktop; do not forward it from a locked console.
    wchar_t name[64]{};
    DWORD needed;
    HDESK input = OpenInputDesktop(0, FALSE, DESKTOP_READOBJECTS);
    bool unlocked = input && GetUserObjectInformationW(input, UOI_NAME, name, sizeof(name), &needed) &&
                    _wcsicmp(name, L"Default") == 0;
    if (input) CloseDesktop(input);
    std::vector<char> samples;
    HRESULT hr = E_ACCESSDENIED;
    if (unlocked) {
        loopback.start();
        hr = loopback.take(samples);
    }
    if (hr == S_FALSE) return;
    auto it = rfbGetClientIterator(screen);
    while (auto cl = rfbClientIteratorNext(it)) {
        auto found = peers.find(cl);
        if (found == peers.end() || !found->second.requested || cl->state != rfbClientRec::RFB_NORMAL) continue;
        auto &peer = found->second;
        if (FAILED(hr)) {
            peer.requested = peer.started = false;
            notify(cl, false);
            continue;
        }
        if (!peer.started) {
            peer.started = true;
            if (!notify(cl, true)) continue;
        }
        if (!samples.empty()) {
            uint32_t header[] = {htonl(0xff010002u), htonl(static_cast<uint32_t>(samples.size()))};
            if (writeTo(cl, header, sizeof(header))) writeTo(cl, samples.data(), samples.size());
        }
    }
    rfbReleaseClientIterator(it);
    if (FAILED(hr)) loopback.stop();
}
