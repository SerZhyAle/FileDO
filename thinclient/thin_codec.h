// thin_codec.h - Zero-CRT C++17 helpers for filedo_thin.exe (FILEDO-2013, FILEDO-2028).
// Provides Win32 heap/stack buffers, UTF-16/UTF-8 conversion (kernel32 only),
// Win32 CommandLineToArgvW-compatible tokenization (no shell32.dll),
// Go-compatible filepath.Clean, inline FIPS 180-4 SHA-256 (no bcrypt.dll),
// SID string formatting (no advapi32.dll), and strict RFC 8259 JSON encode/decode.
// Zero user32.dll / shell32.dll / bcrypt.dll / advapi32.dll / ucrtbase.dll dependencies.
#pragma once

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif
#include <windows.h>

#include <climits>
#include <cstddef>
#include <cstdint>
#include <cstring>
#include <new>
#include <string_view>
#include <utility>

namespace filedo_thin {

inline void* heapAllocBytes(std::size_t n) noexcept {
    if (n == 0) return nullptr;
    return HeapAlloc(GetProcessHeap(), 0, n);
}

inline void* heapReallocBytes(void* p, std::size_t n) noexcept {
    if (n == 0) {
        if (p) HeapFree(GetProcessHeap(), 0, p);
        return nullptr;
    }
    if (!p) return HeapAlloc(GetProcessHeap(), 0, n);
    return HeapReAlloc(GetProcessHeap(), 0, p, n);
}

inline void heapFreeBytes(void* p) noexcept {
    if (p) HeapFree(GetProcessHeap(), 0, p);
}

inline bool safeMulSize(std::size_t a, std::size_t b, std::size_t& out) noexcept {
    if (a != 0 && b > static_cast<std::size_t>(-1) / a) {
        return false;
    }
    out = a * b;
    return true;
}

inline std::size_t slen(const char* s) noexcept {
    if (!s) return 0;
    const char* p = s;
    while (*p != '\0') ++p;
    return static_cast<std::size_t>(p - s);
}

inline std::size_t wlen(const wchar_t* s) noexcept {
    if (!s) return 0;
    const wchar_t* p = s;
    while (*p != L'\0') ++p;
    return static_cast<std::size_t>(p - s);
}

inline std::string_view sliceSv(std::string_view sv, std::size_t pos, std::size_t count = static_cast<std::size_t>(-1)) noexcept {
    if (pos >= sv.size()) return std::string_view();
    const std::size_t avail = sv.size() - pos;
    return std::string_view(sv.data() + pos, count < avail ? count : avail);
}

inline std::wstring_view sliceWv(std::wstring_view wv, std::size_t pos, std::size_t count = static_cast<std::size_t>(-1)) noexcept {
    if (pos >= wv.size()) return std::wstring_view();
    const std::size_t avail = wv.size() - pos;
    return std::wstring_view(wv.data() + pos, count < avail ? count : avail);
}

inline bool equalsSv(std::string_view a, std::string_view b) noexcept {
    if (a.size() != b.size()) return false;
    if (a.empty()) return true;
    return std::memcmp(a.data(), b.data(), a.size()) == 0;
}

inline bool startsWithSv(std::string_view s, std::string_view prefix) noexcept {
    if (s.size() < prefix.size()) return false;
    if (prefix.empty()) return true;
    return std::memcmp(s.data(), prefix.data(), prefix.size()) == 0;
}

inline bool equalsWv(std::wstring_view a, std::wstring_view b) noexcept {
    if (a.size() != b.size()) return false;
    if (a.empty()) return true;
    return std::memcmp(a.data(), b.data(), a.size() * sizeof(wchar_t)) == 0;
}

inline std::size_t findChar(std::string_view sv, char ch, std::size_t start = 0) noexcept {
    for (std::size_t i = start; i < sv.size(); ++i) {
        if (sv.data()[i] == ch) return i;
    }
    return static_cast<std::size_t>(-1);
}

inline std::size_t findWChar(std::wstring_view wv, wchar_t ch, std::size_t start = 0) noexcept {
    for (std::size_t i = start; i < wv.size(); ++i) {
        if (wv.data()[i] == ch) return i;
    }
    return static_cast<std::size_t>(-1);
}

inline std::size_t findLastOfW(std::wstring_view wv, wchar_t a, wchar_t b) noexcept {
    std::size_t i = wv.size();
    while (i > 0) {
        --i;
        const wchar_t c = wv.data()[i];
        if (c == a || c == b) return i;
    }
    return static_cast<std::size_t>(-1);
}

// Small-buffer-optimized, always-NUL-terminated string buffer backed by GetProcessHeap().
template <typename CharT, std::size_t InlineCap>
class CharBuf {
public:
    CharBuf() noexcept { inline_[0] = static_cast<CharT>(0); }

    CharBuf(const CharBuf& other) noexcept {
        inline_[0] = static_cast<CharT>(0);
        assign(other.data(), other.size());
    }

    CharBuf& operator=(const CharBuf& other) noexcept {
        if (this != &other) {
            assign(other.data(), other.size());
        }
        return *this;
    }

    CharBuf(CharBuf&& other) noexcept {
        if (other.heap_) {
            heap_ = other.heap_;
            cap_ = other.cap_;
            len_ = other.len_;
            oom_ = other.oom_;
            other.heap_ = nullptr;
            other.cap_ = InlineCap;
            other.len_ = 0;
            other.oom_ = false;
            other.inline_[0] = static_cast<CharT>(0);
        } else {
            len_ = other.len_;
            oom_ = other.oom_;
            std::memcpy(inline_, other.inline_, (len_ + 1) * sizeof(CharT));
            other.len_ = 0;
            other.oom_ = false;
            other.inline_[0] = static_cast<CharT>(0);
        }
    }

    CharBuf& operator=(CharBuf&& other) noexcept {
        if (this != &other) {
            if (heap_) {
                heapFreeBytes(heap_);
                heap_ = nullptr;
                cap_ = InlineCap;
            }
            if (other.heap_) {
                heap_ = other.heap_;
                cap_ = other.cap_;
                len_ = other.len_;
                oom_ = other.oom_;
                other.heap_ = nullptr;
                other.cap_ = InlineCap;
                other.len_ = 0;
                other.oom_ = false;
                other.inline_[0] = static_cast<CharT>(0);
            } else {
                len_ = other.len_;
                oom_ = other.oom_;
                std::memcpy(inline_, other.inline_, (len_ + 1) * sizeof(CharT));
                other.len_ = 0;
                other.oom_ = false;
                other.inline_[0] = static_cast<CharT>(0);
            }
        }
        return *this;
    }

    ~CharBuf() noexcept {
        if (heap_) {
            heapFreeBytes(heap_);
        }
    }

    bool ok() const noexcept { return !oom_; }
    bool empty() const noexcept { return len_ == 0; }
    std::size_t size() const noexcept { return len_; }
    std::size_t capacity() const noexcept { return cap_ - 1; }
    CharT* data() noexcept { return heap_ ? heap_ : inline_; }
    const CharT* data() const noexcept { return heap_ ? heap_ : inline_; }
    const CharT* c_str() const noexcept { return data(); }
    CharT& operator[](std::size_t i) noexcept { return data()[i]; }
    const CharT& operator[](std::size_t i) const noexcept { return data()[i]; }
    CharT back() const noexcept { return data()[len_ - 1]; }
    std::basic_string_view<CharT> view() const noexcept { return std::basic_string_view<CharT>(data(), len_); }

    void clear() noexcept {
        len_ = 0;
        oom_ = false;
        data()[0] = static_cast<CharT>(0);
    }

    bool reserve(std::size_t wantChars) noexcept {
        if (oom_) return false;
        std::size_t need = wantChars + 1;
        if (need <= wantChars) {
            oom_ = true;
            return false;
        }
        if (need <= cap_) return true;

        std::size_t newCap = cap_;
        if (newCap < 64) newCap = 64;
        while (newCap < need) {
            if (newCap > static_cast<std::size_t>(-1) / 2) {
                newCap = need;
                break;
            }
            newCap *= 2;
        }
        std::size_t bytes = 0;
        if (!safeMulSize(newCap, sizeof(CharT), bytes)) {
            oom_ = true;
            return false;
        }
        if (!heap_) {
            auto* mem = static_cast<CharT*>(heapAllocBytes(bytes));
            if (!mem) {
                oom_ = true;
                return false;
            }
            std::memcpy(mem, inline_, (len_ + 1) * sizeof(CharT));
            heap_ = mem;
            cap_ = newCap;
        } else {
            auto* mem = static_cast<CharT*>(heapReallocBytes(heap_, bytes));
            if (!mem) {
                oom_ = true;
                return false;
            }
            heap_ = mem;
            cap_ = newCap;
        }
        return true;
    }

    bool resize(std::size_t newLen) noexcept {
        if (!reserve(newLen)) return false;
        len_ = newLen;
        data()[len_] = static_cast<CharT>(0);
        return true;
    }

    bool push(CharT ch) noexcept {
        if (!reserve(len_ + 1)) return false;
        CharT* d = data();
        d[len_++] = ch;
        d[len_] = static_cast<CharT>(0);
        return true;
    }

    bool appendFill(std::size_t count, CharT ch) noexcept {
        if (count == 0) return !oom_;
        if (count > static_cast<std::size_t>(-1) - len_) {
            oom_ = true;
            return false;
        }
        if (!reserve(len_ + count)) return false;
        CharT* d = data();
        for (std::size_t i = 0; i < count; ++i) {
            d[len_ + i] = ch;
        }
        len_ += count;
        d[len_] = static_cast<CharT>(0);
        return true;
    }

    bool append(const CharT* src, std::size_t count) noexcept {
        if (count == 0) return !oom_;
        if (!src) return !oom_;
        if (count > static_cast<std::size_t>(-1) - len_) {
            oom_ = true;
            return false;
        }
        if (!reserve(len_ + count)) return false;
        CharT* d = data();
        std::memcpy(d + len_, src, count * sizeof(CharT));
        len_ += count;
        d[len_] = static_cast<CharT>(0);
        return true;
    }

    bool append(std::basic_string_view<CharT> sv) noexcept {
        return append(sv.data(), sv.size());
    }

    bool append(const CharT* cstr) noexcept {
        if (!cstr) return !oom_;
        const CharT* p = cstr;
        while (*p != static_cast<CharT>(0)) ++p;
        return append(cstr, static_cast<std::size_t>(p - cstr));
    }

    bool assign(const CharT* src, std::size_t count) noexcept {
        clear();
        return append(src, count);
    }

    bool assign(std::basic_string_view<CharT> sv) noexcept {
        clear();
        return append(sv.data(), sv.size());
    }

    bool assign(const CharT* cstr) noexcept {
        clear();
        return append(cstr);
    }

    void erasePrefix(std::size_t count) noexcept {
        if (count == 0) return;
        if (count >= len_) {
            len_ = 0;
            data()[0] = static_cast<CharT>(0);
            return;
        }
        CharT* d = data();
        const std::size_t rem = len_ - count;
        std::memmove(d, d + count, (rem + 1) * sizeof(CharT));
        len_ = rem;
    }

    std::size_t find(CharT ch, std::size_t start = 0) const noexcept {
        const CharT* d = data();
        for (std::size_t i = start; i < len_; ++i) {
            if (d[i] == ch) return i;
        }
        return static_cast<std::size_t>(-1);
    }

private:
    CharT* heap_ = nullptr;
    std::size_t cap_ = InlineCap;
    std::size_t len_ = 0;
    bool oom_ = false;
    CharT inline_[InlineCap]{};
};

using StrBuf = CharBuf<char, 256>;
using WBuf = CharBuf<wchar_t, 256>;

// Minimal movable dynamic array backed by GetProcessHeap() with placement new.
template <typename T>
class Arr {
public:
    Arr() noexcept = default;
    Arr(const Arr&) = delete;
    Arr& operator=(const Arr&) = delete;

    Arr(Arr&& other) noexcept
        : data_(other.data_), size_(other.size_), cap_(other.cap_), oom_(other.oom_) {
        other.data_ = nullptr;
        other.size_ = 0;
        other.cap_ = 0;
        other.oom_ = false;
    }

    Arr& operator=(Arr&& other) noexcept {
        if (this != &other) {
            clear();
            heapFreeBytes(data_);
            data_ = other.data_;
            size_ = other.size_;
            cap_ = other.cap_;
            oom_ = other.oom_;
            other.data_ = nullptr;
            other.size_ = 0;
            other.cap_ = 0;
            other.oom_ = false;
        }
        return *this;
    }

    ~Arr() noexcept {
        clear();
        heapFreeBytes(data_);
    }

    bool ok() const noexcept { return !oom_; }
    bool empty() const noexcept { return size_ == 0; }
    std::size_t size() const noexcept { return size_; }
    T* data() noexcept { return data_; }
    const T* data() const noexcept { return data_; }
    T& operator[](std::size_t i) noexcept { return data_[i]; }
    const T& operator[](std::size_t i) const noexcept { return data_[i]; }
    T& back() noexcept { return data_[size_ - 1]; }
    const T& back() const noexcept { return data_[size_ - 1]; }

    void clear() noexcept {
        for (std::size_t i = size_; i > 0; --i) {
            data_[i - 1].~T();
        }
        size_ = 0;
        oom_ = false;
    }

    bool reserve(std::size_t want) noexcept {
        if (oom_) return false;
        if (want <= cap_) return true;
        std::size_t newCap = cap_ == 0 ? 8 : cap_;
        while (newCap < want) {
            if (newCap > static_cast<std::size_t>(-1) / 2) {
                newCap = want;
                break;
            }
            newCap *= 2;
        }
        std::size_t bytes = 0;
        if (!safeMulSize(newCap, sizeof(T), bytes)) {
            oom_ = true;
            return false;
        }
        auto* next = static_cast<T*>(heapAllocBytes(bytes));
        if (!next) {
            oom_ = true;
            return false;
        }
        for (std::size_t i = 0; i < size_; ++i) {
            ::new (static_cast<void*>(next + i)) T(std::move(data_[i]));
            data_[i].~T();
        }
        heapFreeBytes(data_);
        data_ = next;
        cap_ = newCap;
        return true;
    }

    bool push(T&& value) noexcept {
        if (!reserve(size_ + 1)) return false;
        ::new (static_cast<void*>(data_ + size_)) T(std::move(value));
        ++size_;
        return true;
    }

    bool push(const T& value) noexcept {
        if (!reserve(size_ + 1)) return false;
        ::new (static_cast<void*>(data_ + size_)) T(value);
        ++size_;
        return true;
    }

    void pop() noexcept {
        if (size_ > 0) {
            --size_;
            data_[size_].~T();
        }
    }

private:
    T* data_ = nullptr;
    std::size_t size_ = 0;
    std::size_t cap_ = 0;
    bool oom_ = false;
};

template <std::size_t Cap>
inline bool appendUint64(CharBuf<char, Cap>& out, std::uint64_t val) noexcept {
    char digits[24];
    int n = 0;
    do {
        digits[n++] = static_cast<char>('0' + (val % 10ULL));
        val /= 10ULL;
    } while (val != 0);
    for (int i = n - 1; i >= 0; --i) {
        if (!out.push(digits[i])) return false;
    }
    return true;
}

template <std::size_t Cap>
inline bool appendUint64W(CharBuf<wchar_t, Cap>& out, std::uint64_t val) noexcept {
    wchar_t digits[24];
    int n = 0;
    do {
        digits[n++] = static_cast<wchar_t>(L'0' + (val % 10ULL));
        val /= 10ULL;
    } while (val != 0);
    for (int i = n - 1; i >= 0; --i) {
        if (!out.push(digits[i])) return false;
    }
    return true;
}

template <std::size_t Cap>
inline bool appendHexUint64W(CharBuf<wchar_t, Cap>& out, std::uint64_t val) noexcept {
    static constexpr wchar_t kHex[] = L"0123456789abcdef";
    wchar_t digits[20];
    int n = 0;
    do {
        digits[n++] = kHex[val & 0x0FULL];
        val >>= 4;
    } while (val != 0);
    for (int i = n - 1; i >= 0; --i) {
        if (!out.push(digits[i])) return false;
    }
    return true;
}

// Formats a Windows SID into S-<rev>-<auth>-<sub0>-... matching ConvertSidToStringSidW
// without importing advapi32.dll.
inline bool formatSidToWide(PSID sid, WBuf& out) noexcept {
    out.clear();
    if (!sid || !IsValidSid(sid)) return false;
    const auto* raw = static_cast<const std::uint8_t*>(sid);
    const std::uint8_t rev = raw[0];
    const PSID_IDENTIFIER_AUTHORITY ia = GetSidIdentifierAuthority(sid);
    const PUCHAR subCountPtr = GetSidSubAuthorityCount(sid);
    if (!ia || !subCountPtr) return false;

    std::uint64_t auth = 0;
    for (int i = 0; i < 6; ++i) {
        auth = (auth << 8) | static_cast<std::uint64_t>(ia->Value[i]);
    }

    if (!out.append(L"S-", 2)) return false;
    if (!appendUint64W(out, rev)) return false;
    if (!out.push(L'-')) return false;
    if (auth <= 0xFFFFFFFFULL) {
        if (!appendUint64W(out, auth)) return false;
    } else {
        if (!out.append(L"0x", 2)) return false;
        if (!appendHexUint64W(out, auth)) return false;
    }

    const UCHAR count = *subCountPtr;
    for (UCHAR i = 0; i < count; ++i) {
        const PDWORD sub = GetSidSubAuthority(sid, i);
        if (!sub) return false;
        if (!out.push(L'-')) return false;
        if (!appendUint64W(out, *sub)) return false;
    }
    return out.ok();
}

inline bool wideToUtf8(std::wstring_view in, StrBuf& out) noexcept {
    out.clear();
    if (in.empty()) return true;
    if (in.size() > static_cast<std::size_t>(INT_MAX)) return false;
    const int needed = WideCharToMultiByte(
        CP_UTF8, WC_ERR_INVALID_CHARS,
        in.data(), static_cast<int>(in.size()),
        nullptr, 0, nullptr, nullptr);
    if (needed <= 0) return false;
    if (!out.resize(static_cast<std::size_t>(needed))) return false;
    const int written = WideCharToMultiByte(
        CP_UTF8, WC_ERR_INVALID_CHARS,
        in.data(), static_cast<int>(in.size()),
        out.data(), needed, nullptr, nullptr);
    if (written <= 0) {
        out.clear();
        return false;
    }
    return true;
}

inline bool utf8ToWide(std::string_view in, WBuf& out) noexcept {
    out.clear();
    if (in.empty()) return true;
    if (in.size() > static_cast<std::size_t>(INT_MAX)) return false;
    const int needed = MultiByteToWideChar(
        CP_UTF8, MB_ERR_INVALID_CHARS,
        in.data(), static_cast<int>(in.size()),
        nullptr, 0);
    if (needed <= 0) return false;
    if (!out.resize(static_cast<std::size_t>(needed))) return false;
    const int written = MultiByteToWideChar(
        CP_UTF8, MB_ERR_INVALID_CHARS,
        in.data(), static_cast<int>(in.size()),
        out.data(), needed);
    if (written <= 0) {
        out.clear();
        return false;
    }
    return true;
}

inline bool asciiLower(std::string_view s, StrBuf& out) noexcept {
    out.clear();
    if (!out.reserve(s.size())) return false;
    for (std::size_t i = 0; i < s.size(); ++i) {
        unsigned char c = static_cast<unsigned char>(s.data()[i]);
        if (c >= 'A' && c <= 'Z') c = static_cast<unsigned char>(c - 'A' + 'a');
        if (!out.push(static_cast<char>(c))) return false;
    }
    return true;
}

inline bool asciiUpper(std::string_view s, StrBuf& out) noexcept {
    out.clear();
    if (!out.reserve(s.size())) return false;
    for (std::size_t i = 0; i < s.size(); ++i) {
        unsigned char c = static_cast<unsigned char>(s.data()[i]);
        if (c >= 'a' && c <= 'z') c = static_cast<unsigned char>(c - 'a' + 'A');
        if (!out.push(static_cast<char>(c))) return false;
    }
    return true;
}

inline bool equalsIgnoreCaseAscii(std::string_view a, std::string_view b) noexcept {
    if (a.size() != b.size()) return false;
    for (std::size_t i = 0; i < a.size(); ++i) {
        unsigned char ca = static_cast<unsigned char>(a.data()[i]);
        unsigned char cb = static_cast<unsigned char>(b.data()[i]);
        if (ca >= 'A' && ca <= 'Z') ca = static_cast<unsigned char>(ca - 'A' + 'a');
        if (cb >= 'A' && cb <= 'Z') cb = static_cast<unsigned char>(cb - 'A' + 'a');
        if (ca != cb) return false;
    }
    return true;
}

inline bool startsWithIgnoreCaseAscii(std::string_view s, std::string_view prefix) noexcept {
    if (s.size() < prefix.size()) return false;
    return equalsIgnoreCaseAscii(sliceSv(s, 0, prefix.size()), prefix);
}

inline bool isWideSpace(wchar_t c) noexcept {
    return c == L' ' || c == L'\t' || c == L'\n' || c == L'\v' || c == L'\f' || c == L'\r' ||
           c == 0x0085 || c == 0x00A0;
}

inline std::wstring_view trimWideSpace(std::wstring_view s) noexcept {
    std::size_t start = 0;
    while (start < s.size() && isWideSpace(s.data()[start])) ++start;
    std::size_t end = s.size();
    while (end > start && isWideSpace(s.data()[end - 1])) --end;
    return sliceWv(s, start, end - start);
}

inline bool isAsciiSpace(char c) noexcept {
    return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f';
}

inline bool isAllWideSpace(std::wstring_view s) noexcept {
    for (std::size_t i = 0; i < s.size(); ++i) {
        if (!isWideSpace(s.data()[i])) return false;
    }
    return true;
}

// Win32 CommandLineToArgvW-compatible tokenizer (no shell32.dll import).
inline bool tokenizeCommandLineW(const wchar_t* cmdLine, Arr<WBuf>& args) noexcept {
    args.clear();
    if (!cmdLine || *cmdLine == L'\0') return true;

    const wchar_t* p = cmdLine;
    // argv[0]: toggle inQuotes on '"' without backslash escaping.
    WBuf arg0;
    bool inQuotes = false;
    while (*p != L'\0' && (inQuotes || (*p != L' ' && *p != L'\t'))) {
        if (*p == L'"') {
            inQuotes = !inQuotes;
        } else {
            if (!arg0.push(*p)) return false;
        }
        ++p;
    }
    if (!args.push(std::move(arg0))) return false;

    // argv[1..]: standard Win32 backslash-quote rules.
    while (*p != L'\0') {
        while (*p == L' ' || *p == L'\t') ++p;
        if (*p == L'\0') break;

        WBuf arg;
        inQuotes = false;
        for (;;) {
            std::size_t backslashes = 0;
            while (*p == L'\\') {
                ++backslashes;
                ++p;
            }
            if (*p == L'"') {
                if (!arg.appendFill(backslashes / 2, L'\\')) return false;
                if ((backslashes & 1u) != 0) {
                    if (!arg.push(L'"')) return false;
                    ++p;
                } else if (inQuotes && p[1] == L'"') {
                    if (!arg.push(L'"')) return false;
                    p += 2;
                } else {
                    inQuotes = !inQuotes;
                    ++p;
                }
                continue;
            }
            if (!arg.appendFill(backslashes, L'\\')) return false;
            if (*p == L'\0' || (!inQuotes && (*p == L' ' || *p == L'\t'))) {
                break;
            }
            if (!arg.push(*p)) return false;
            ++p;
        }
        if (!args.push(std::move(arg))) return false;
    }
    return args.ok();
}

inline bool isAsciiAlphaW(wchar_t c) noexcept {
    return (c >= L'a' && c <= L'z') || (c >= L'A' && c <= L'Z');
}

inline bool isPathSepW(wchar_t c) noexcept {
    return c == L'\\' || c == L'/';
}

inline std::size_t windowsVolumeNameLen(std::wstring_view path) noexcept {
    if (path.size() < 2) return 0;
    const wchar_t* d = path.data();
    if (isAsciiAlphaW(d[0]) && d[1] == L':') {
        return 2;
    }
    if (!isPathSepW(d[0]) || !isPathSepW(d[1])) {
        return 0;
    }
    if (path.size() >= 4 && d[2] == L'?' && isPathSepW(d[3])) {
        // Extended-length path \\?\X: or \\?\UNC\host\share
        const std::wstring_view tail = sliceWv(path, 4);
        if (tail.size() >= 2 && isAsciiAlphaW(tail.data()[0]) && tail.data()[1] == L':') {
            return 6;
        }
        if (tail.size() >= 4 &&
            (tail.data()[0] == L'U' || tail.data()[0] == L'u') &&
            (tail.data()[1] == L'N' || tail.data()[1] == L'n') &&
            (tail.data()[2] == L'C' || tail.data()[2] == L'c') &&
            isPathSepW(tail.data()[3])) {
            std::size_t i = 8;
            while (i < path.size() && !isPathSepW(d[i])) ++i;
            if (i >= path.size()) return path.size();
            while (i < path.size() && isPathSepW(d[i])) ++i;
            if (i >= path.size()) return path.size();
            while (i < path.size() && !isPathSepW(d[i])) ++i;
            return i;
        }
        return 4;
    }
    if (path.size() >= 4 && d[2] == L'.' && isPathSepW(d[3])) {
        std::size_t i = 4;
        while (i < path.size() && !isPathSepW(d[i])) ++i;
        return i;
    }
    if (path.size() >= 5 && !isPathSepW(d[2])) {
        // UNC \\host\share
        std::size_t r = 2;
        while (r < path.size() && !isPathSepW(d[r])) ++r;
        if (r >= path.size()) return path.size();
        while (r < path.size() && isPathSepW(d[r])) ++r;
        if (r >= path.size()) return path.size();
        while (r < path.size() && !isPathSepW(d[r])) ++r;
        return r;
    }
    return 0;
}

// Go filepath.Clean-compatible Windows path normalization.
inline bool cleanWindowsPath(std::wstring_view raw, WBuf& out) noexcept {
    out.clear();
    if (raw.empty()) return out.push(L'.');

    WBuf path;
    if (!path.assign(raw)) return false;
    for (std::size_t i = 0; i < path.size(); ++i) {
        if (path[i] == L'/') path[i] = L'\\';
    }

    const std::wstring_view pv = path.view();
    const std::size_t volLen = windowsVolumeNameLen(pv);
    const std::wstring_view vol = sliceWv(pv, 0, volLen);
    const std::wstring_view rest = sliceWv(pv, volLen);
    const bool rooted = !rest.empty() && rest.data()[0] == L'\\';

    Arr<std::wstring_view> parts;
    std::size_t i = 0;
    while (i < rest.size()) {
        while (i < rest.size() && rest.data()[i] == L'\\') ++i;
        if (i >= rest.size()) break;
        const std::size_t start = i;
        while (i < rest.size() && rest.data()[i] != L'\\') ++i;
        const std::wstring_view seg = sliceWv(rest, start, i - start);
        if (equalsWv(seg, L".")) {
            continue;
        }
        if (equalsWv(seg, L"..")) {
            if (!parts.empty() && !equalsWv(parts.back(), L"..")) {
                parts.pop();
            } else if (!rooted) {
                if (!parts.push(seg)) return false;
            }
            continue;
        }
        if (!parts.push(seg)) return false;
    }

    if (!out.reserve(path.size() + 2)) return false;
    if (!out.append(vol)) return false;
    if (rooted) {
        if (!out.push(L'\\')) return false;
    }
    for (std::size_t k = 0; k < parts.size(); ++k) {
        if (k > 0 && !out.push(L'\\')) return false;
        if (!out.append(parts[k])) return false;
    }
    if (!rooted && parts.empty()) {
        if (!out.push(L'.')) return false;
    }
    return out.ok();
}

inline bool isAbsoluteWindowsPath(std::wstring_view p) noexcept {
    if (p.empty()) return false;
    const wchar_t* d = p.data();
    if (isPathSepW(d[0])) return true;
    return p.size() >= 3 && isAsciiAlphaW(d[0]) && d[1] == L':' && isPathSepW(d[2]);
}

// Kernel32-only Unicode lowercase (avoids importing user32.dll for CharLowerBuffW).
// Uses an inline ASCII loop when all code units are < 0x80 to avoid loading NLS tables.
inline bool lowerUnicodeKernel32(std::wstring_view s, WBuf& out) noexcept {
    out.clear();
    if (s.empty()) return true;
    bool allAscii = true;
    const wchar_t* d = s.data();
    for (std::size_t i = 0; i < s.size(); ++i) {
        if (d[i] >= 0x80) {
            allAscii = false;
            break;
        }
    }
    if (allAscii || s.size() > static_cast<std::size_t>(INT_MAX)) {
        if (!out.assign(s)) return false;
        for (std::size_t i = 0; i < out.size(); ++i) {
            if (out[i] >= L'A' && out[i] <= L'Z') {
                out[i] = static_cast<wchar_t>(out[i] - L'A' + L'a');
            }
        }
        return true;
    }
    const int needed = LCMapStringEx(
        LOCALE_NAME_INVARIANT, LCMAP_LOWERCASE,
        s.data(), static_cast<int>(s.size()),
        nullptr, 0, nullptr, nullptr, 0);
    if (needed <= 0) {
        if (!out.assign(s)) return false;
        for (std::size_t i = 0; i < out.size(); ++i) {
            if (out[i] >= L'A' && out[i] <= L'Z') {
                out[i] = static_cast<wchar_t>(out[i] - L'A' + L'a');
            }
        }
        return true;
    }
    if (!out.resize(static_cast<std::size_t>(needed))) return false;
    const int written = LCMapStringEx(
        LOCALE_NAME_INVARIANT, LCMAP_LOWERCASE,
        s.data(), static_cast<int>(s.size()),
        out.data(), needed, nullptr, nullptr, 0);
    if (written <= 0) {
        if (!out.assign(s)) return false;
        for (std::size_t i = 0; i < out.size(); ++i) {
            if (out[i] >= L'A' && out[i] <= L'Z') {
                out[i] = static_cast<wchar_t>(out[i] - L'A' + L'a');
            }
        }
    }
    return true;
}

// Inline FIPS 180-4 SHA-256 (zero heap allocations, no bcrypt.dll import).
inline std::uint32_t sha256Rotr(std::uint32_t x, unsigned n) noexcept {
    return (x >> n) | (x << (32u - n));
}

inline void sha256Compress(std::uint32_t state[8], const std::uint8_t block[64]) noexcept {
    static constexpr std::uint32_t kRound[64] = {
        0x428a2f98u, 0x71374491u, 0xb5c0fbcfu, 0xe9b5dba5u, 0x3956c25bu, 0x59f111f1u, 0x923f82a4u, 0xab1c5ed5u,
        0xd807aa98u, 0x12835b01u, 0x243185beu, 0x550c7dc3u, 0x72be5d74u, 0x80deb1feu, 0x9bdc06a7u, 0xc19bf174u,
        0xe49b69c1u, 0xefbe4786u, 0x0fc19dc6u, 0x240ca1ccu, 0x2de92c6fu, 0x4a7484aau, 0x5cb0a9dcu, 0x76f988dau,
        0x983e5152u, 0xa831c66du, 0xb00327c8u, 0xbf597fc7u, 0xc6e00bf3u, 0xd5a79147u, 0x06ca6351u, 0x14292967u,
        0x27b70a85u, 0x2e1b2138u, 0x4d2c6dfcu, 0x53380d13u, 0x650a7354u, 0x766a0abbu, 0x81c2c92eu, 0x92722c85u,
        0xa2bfe8a1u, 0xa81a664bu, 0xc24b8b70u, 0xc76c51a3u, 0xd192e819u, 0xd6990624u, 0xf40e3585u, 0x106aa070u,
        0x19a4c116u, 0x1e376c08u, 0x2748774cu, 0x34b0bcb5u, 0x391c0cb3u, 0x4ed8aa4au, 0x5b9cca4fu, 0x682e6ff3u,
        0x748f82eeu, 0x78a5636fu, 0x84c87814u, 0x8cc70208u, 0x90befffau, 0xa4506cebu, 0xbef9a3f7u, 0xc67178f2u,
    };

    std::uint32_t w[64];
    for (int i = 0; i < 16; ++i) {
        w[i] = (static_cast<std::uint32_t>(block[i * 4]) << 24) |
               (static_cast<std::uint32_t>(block[i * 4 + 1]) << 16) |
               (static_cast<std::uint32_t>(block[i * 4 + 2]) << 8) |
               (static_cast<std::uint32_t>(block[i * 4 + 3]));
    }
    for (int i = 16; i < 64; ++i) {
        const std::uint32_t s0 = sha256Rotr(w[i - 15], 7) ^ sha256Rotr(w[i - 15], 18) ^ (w[i - 15] >> 3);
        const std::uint32_t s1 = sha256Rotr(w[i - 2], 17) ^ sha256Rotr(w[i - 2], 19) ^ (w[i - 2] >> 10);
        w[i] = w[i - 16] + s0 + w[i - 7] + s1;
    }

    std::uint32_t a = state[0], b = state[1], c = state[2], d = state[3];
    std::uint32_t e = state[4], f = state[5], g = state[6], h = state[7];
    for (int i = 0; i < 64; ++i) {
        const std::uint32_t S1 = sha256Rotr(e, 6) ^ sha256Rotr(e, 11) ^ sha256Rotr(e, 25);
        const std::uint32_t ch = (e & f) ^ ((~e) & g);
        const std::uint32_t temp1 = h + S1 + ch + kRound[i] + w[i];
        const std::uint32_t S0 = sha256Rotr(a, 2) ^ sha256Rotr(a, 13) ^ sha256Rotr(a, 22);
        const std::uint32_t maj = (a & b) ^ (a & c) ^ (b & c);
        const std::uint32_t temp2 = S0 + maj;

        h = g;
        g = f;
        f = e;
        e = d + temp1;
        d = c;
        c = b;
        b = a;
        a = temp1 + temp2;
    }

    state[0] += a;
    state[1] += b;
    state[2] += c;
    state[3] += d;
    state[4] += e;
    state[5] += f;
    state[6] += g;
    state[7] += h;
}

inline void sha256(const std::uint8_t* data, std::size_t len, std::uint8_t out[32]) noexcept {
    std::uint32_t state[8] = {
        0x6a09e667u, 0xbb67ae85u, 0x3c6ef372u, 0xa54ff53au,
        0x510e527fu, 0x9b05688cu, 0x1f83d9abu, 0x5be0cd19u,
    };
    std::uint8_t block[64];
    std::size_t offset = 0;
    while (len - offset >= 64) {
        sha256Compress(state, data + offset);
        offset += 64;
    }
    const std::size_t rem = len - offset;
    std::memset(block, 0, sizeof(block));
    if (rem > 0) {
        std::memcpy(block, data + offset, rem);
    }
    block[rem] = 0x80u;
    if (rem >= 56) {
        sha256Compress(state, block);
        std::memset(block, 0, sizeof(block));
    }
    const std::uint64_t bitLen = static_cast<std::uint64_t>(len) * 8ULL;
    for (int i = 0; i < 8; ++i) {
        block[56 + i] = static_cast<std::uint8_t>((bitLen >> (56 - i * 8)) & 0xFFu);
    }
    sha256Compress(state, block);
    for (int i = 0; i < 8; ++i) {
        out[i * 4] = static_cast<std::uint8_t>((state[i] >> 24) & 0xFFu);
        out[i * 4 + 1] = static_cast<std::uint8_t>((state[i] >> 16) & 0xFFu);
        out[i * 4 + 2] = static_cast<std::uint8_t>((state[i] >> 8) & 0xFFu);
        out[i * 4 + 3] = static_cast<std::uint8_t>(state[i] & 0xFFu);
    }
}

// Matches gateway.StateDirScopeSuffix in gateway/pipe_windows.go.
inline bool stateDirScopeSuffix(std::wstring_view stateDir, WBuf& suffix) noexcept {
    suffix.clear();
    const std::wstring_view trimmed = trimWideSpace(stateDir);
    if (trimmed.empty()) return true;
    WBuf cleaned;
    if (!cleanWindowsPath(trimmed, cleaned)) return false;
    WBuf lowered;
    if (!lowerUnicodeKernel32(cleaned.view(), lowered)) return false;
    StrBuf utf8;
    if (!wideToUtf8(lowered.view(), utf8)) return false;
    std::uint8_t sum[32];
    sha256(reinterpret_cast<const std::uint8_t*>(utf8.data()), utf8.size(), sum);

    static constexpr wchar_t kHex[] = L"0123456789abcdef";
    if (!suffix.reserve(13)) return false;
    suffix.push(L'_');
    for (int i = 0; i < 6; ++i) {
        suffix.push(kHex[(sum[i] >> 4) & 0x0Fu]);
        suffix.push(kHex[sum[i] & 0x0Fu]);
    }
    return suffix.ok();
}

// JSON encoder (no HTML escaping, matching Go json.Encoder with SetEscapeHTML(false)).
inline bool appendJsonString(StrBuf& out, std::string_view s) noexcept {
    static constexpr char kHex[] = "0123456789abcdef";
    if (!out.push('"')) return false;
    const char* p = s.data();
    const char* end = p + s.size();
    const char* run = p;
    while (p < end) {
        const unsigned char c = static_cast<unsigned char>(*p);
        const char* esc = nullptr;
        switch (c) {
            case '"': esc = "\\\""; break;
            case '\\': esc = "\\\\"; break;
            case '\b': esc = "\\b"; break;
            case '\f': esc = "\\f"; break;
            case '\n': esc = "\\n"; break;
            case '\r': esc = "\\r"; break;
            case '\t': esc = "\\t"; break;
            default: break;
        }
        if (esc) {
            if (p > run && !out.append(run, static_cast<std::size_t>(p - run))) return false;
            if (!out.append(esc, 2)) return false;
            ++p;
            run = p;
        } else if (c < 0x20u) {
            if (p > run && !out.append(run, static_cast<std::size_t>(p - run))) return false;
            char ubuf[6] = {'\\', 'u', '0', '0', kHex[(c >> 4) & 0x0Fu], kHex[c & 0x0Fu]};
            if (!out.append(ubuf, 6)) return false;
            ++p;
            run = p;
        } else {
            ++p;
        }
    }
    if (p > run && !out.append(run, static_cast<std::size_t>(p - run))) return false;
    return out.push('"');
}

// Strict RFC 8259 JSON parser for gateway NDJSON frames.
struct JsonKv;

struct JsonValue {
    enum class Type { Null, Bool, Int, Number, String, Array, Object };

    Type type = Type::Null;
    bool boolVal = false;
    std::int64_t intVal = 0;
    StrBuf strVal;
    Arr<JsonValue> arrVal;
    Arr<JsonKv> objVal;

    JsonValue() noexcept = default;
    JsonValue(const JsonValue&) = delete;
    JsonValue& operator=(const JsonValue&) = delete;
    JsonValue(JsonValue&&) noexcept;
    JsonValue& operator=(JsonValue&&) noexcept;
    ~JsonValue() noexcept;

    const JsonValue* findField(std::string_view key) const noexcept;

    bool getStringView(std::string_view key, std::string_view& out) const noexcept {
        const JsonValue* v = findField(key);
        if (!v || v->type != Type::String) return false;
        out = v->strVal.view();
        return true;
    }

    bool getBool(std::string_view key, bool& out) const noexcept {
        const JsonValue* v = findField(key);
        if (!v || v->type != Type::Bool) return false;
        out = v->boolVal;
        return true;
    }

    bool getInt(std::string_view key, std::int64_t& out) const noexcept {
        const JsonValue* v = findField(key);
        if (!v || v->type != Type::Int) return false;
        out = v->intVal;
        return true;
    }

    const JsonValue* getObject(std::string_view key) const noexcept {
        const JsonValue* v = findField(key);
        if (!v || v->type != Type::Object) return nullptr;
        return v;
    }
};

struct JsonKv {
    StrBuf key;
    JsonValue val;

    JsonKv() noexcept = default;
    JsonKv(StrBuf&& k, JsonValue&& v) noexcept : key(std::move(k)), val(std::move(v)) {}
    JsonKv(const JsonKv&) = delete;
    JsonKv& operator=(const JsonKv&) = delete;
    JsonKv(JsonKv&& other) noexcept : key(std::move(other.key)), val(std::move(other.val)) {}
    JsonKv& operator=(JsonKv&& other) noexcept {
        if (this != &other) {
            key = std::move(other.key);
            val = std::move(other.val);
        }
        return *this;
    }
};

inline JsonValue::JsonValue(JsonValue&& other) noexcept
    : type(other.type),
      boolVal(other.boolVal),
      intVal(other.intVal),
      strVal(std::move(other.strVal)),
      arrVal(std::move(other.arrVal)),
      objVal(std::move(other.objVal)) {
    other.type = Type::Null;
}

inline JsonValue& JsonValue::operator=(JsonValue&& other) noexcept {
    if (this != &other) {
        type = other.type;
        boolVal = other.boolVal;
        intVal = other.intVal;
        strVal = std::move(other.strVal);
        arrVal = std::move(other.arrVal);
        objVal = std::move(other.objVal);
        other.type = Type::Null;
    }
    return *this;
}

inline JsonValue::~JsonValue() noexcept = default;

inline const JsonValue* JsonValue::findField(std::string_view key) const noexcept {
    if (type != Type::Object) return nullptr;
    for (std::size_t i = 0; i < objVal.size(); ++i) {
        if (equalsSv(objVal[i].key.view(), key)) return &objVal[i].val;
    }
    return nullptr;
}

class JsonParser {
public:
    explicit JsonParser(std::string_view input) noexcept
        : p_(input.data()), end_(input.data() + input.size()) {}

    bool parseRootObject(JsonValue& root) noexcept {
        // Strip optional UTF-8 BOM to match gateway.DecodeFrame.
        if (static_cast<std::size_t>(end_ - p_) >= 3 &&
            static_cast<unsigned char>(p_[0]) == 0xEFu &&
            static_cast<unsigned char>(p_[1]) == 0xBBu &&
            static_cast<unsigned char>(p_[2]) == 0xBFu) {
            p_ += 3;
        }
        skipWs();
        if (p_ >= end_ || *p_ != '{') return false;
        if (!parseObject(root, 0)) return false;
        skipWs();
        return p_ == end_;
    }

private:
    static constexpr int kMaxDepth = 64;
    const char* p_;
    const char* end_;

    void skipWs() noexcept {
        while (p_ < end_ && (*p_ == ' ' || *p_ == '\t' || *p_ == '\n' || *p_ == '\r')) {
            ++p_;
        }
    }

    static bool hexDigit(char c, std::uint32_t& out) noexcept {
        if (c >= '0' && c <= '9') {
            out = static_cast<std::uint32_t>(c - '0');
            return true;
        }
        if (c >= 'a' && c <= 'f') {
            out = static_cast<std::uint32_t>(10 + (c - 'a'));
            return true;
        }
        if (c >= 'A' && c <= 'F') {
            out = static_cast<std::uint32_t>(10 + (c - 'A'));
            return true;
        }
        return false;
    }

    bool parseHex4(std::uint32_t& out) noexcept {
        if (end_ - p_ < 4) return false;
        std::uint32_t v = 0;
        for (int i = 0; i < 4; ++i) {
            std::uint32_t d = 0;
            if (!hexDigit(p_[i], d)) return false;
            v = (v << 4) | d;
        }
        p_ += 4;
        out = v;
        return true;
    }

    static bool appendUtf8(StrBuf& out, std::uint32_t cp) noexcept {
        if (cp <= 0x7Fu) {
            return out.push(static_cast<char>(cp));
        }
        if (cp <= 0x7FFu) {
            char b[2] = {
                static_cast<char>(0xC0u | (cp >> 6)),
                static_cast<char>(0x80u | (cp & 0x3Fu)),
            };
            return out.append(b, 2);
        }
        if (cp <= 0xFFFFu) {
            char b[3] = {
                static_cast<char>(0xE0u | (cp >> 12)),
                static_cast<char>(0x80u | ((cp >> 6) & 0x3Fu)),
                static_cast<char>(0x80u | (cp & 0x3Fu)),
            };
            return out.append(b, 3);
        }
        char b[4] = {
            static_cast<char>(0xF0u | (cp >> 18)),
            static_cast<char>(0x80u | ((cp >> 12) & 0x3Fu)),
            static_cast<char>(0x80u | ((cp >> 6) & 0x3Fu)),
            static_cast<char>(0x80u | (cp & 0x3Fu)),
        };
        return out.append(b, 4);
    }

    bool parseString(StrBuf& out) noexcept {
        out.clear();
        if (p_ >= end_ || *p_ != '"') return false;
        ++p_;
        const char* run = p_;
        while (p_ < end_) {
            const unsigned char c = static_cast<unsigned char>(*p_);
            if (c == '"') {
                if (p_ > run && !out.append(run, static_cast<std::size_t>(p_ - run))) return false;
                ++p_;
                return out.ok();
            }
            if (c < 0x20u) return false;
            if (c == '\\') {
                if (p_ > run && !out.append(run, static_cast<std::size_t>(p_ - run))) return false;
                ++p_;
                if (p_ >= end_) return false;
                const char esc = *p_++;
                bool ok = true;
                switch (esc) {
                    case '"': ok = out.push('"'); break;
                    case '\\': ok = out.push('\\'); break;
                    case '/': ok = out.push('/'); break;
                    case 'b': ok = out.push('\b'); break;
                    case 'f': ok = out.push('\f'); break;
                    case 'n': ok = out.push('\n'); break;
                    case 'r': ok = out.push('\r'); break;
                    case 't': ok = out.push('\t'); break;
                    case 'u': {
                        std::uint32_t u1 = 0;
                        if (!parseHex4(u1)) return false;
                        if (u1 >= 0xD800u && u1 <= 0xDBFFu) {
                            if (end_ - p_ < 2 || p_[0] != '\\' || p_[1] != 'u') return false;
                            p_ += 2;
                            std::uint32_t u2 = 0;
                            if (!parseHex4(u2) || u2 < 0xDC00u || u2 > 0xDFFFu) return false;
                            const std::uint32_t cp = 0x10000u + (((u1 - 0xD800u) << 10) | (u2 - 0xDC00u));
                            ok = appendUtf8(out, cp);
                        } else if (u1 >= 0xDC00u && u1 <= 0xDFFFu) {
                            return false;
                        } else {
                            ok = appendUtf8(out, u1);
                        }
                        break;
                    }
                    default: return false;
                }
                if (!ok) return false;
                run = p_;
                continue;
            }
            ++p_;
        }
        return false;
    }

    bool parseLiteral(const char* lit, std::size_t len) noexcept {
        if (static_cast<std::size_t>(end_ - p_) < len) return false;
        if (std::memcmp(p_, lit, len) != 0) return false;
        p_ += len;
        return true;
    }

    bool parseNumber(JsonValue& out) noexcept {
        const char* start = p_;
        bool neg = false;
        if (p_ < end_ && *p_ == '-') {
            neg = true;
            ++p_;
        }
        if (p_ >= end_) return false;
        if (*p_ == '0') {
            ++p_;
            if (p_ < end_ && *p_ >= '0' && *p_ <= '9') return false;
        } else if (*p_ >= '1' && *p_ <= '9') {
            while (p_ < end_ && *p_ >= '0' && *p_ <= '9') ++p_;
        } else {
            return false;
        }
        bool isFloat = false;
        if (p_ < end_ && *p_ == '.') {
            isFloat = true;
            ++p_;
            if (p_ >= end_ || *p_ < '0' || *p_ > '9') return false;
            while (p_ < end_ && *p_ >= '0' && *p_ <= '9') ++p_;
        }
        if (p_ < end_ && (*p_ == 'e' || *p_ == 'E')) {
            isFloat = true;
            ++p_;
            if (p_ < end_ && (*p_ == '+' || *p_ == '-')) ++p_;
            if (p_ >= end_ || *p_ < '0' || *p_ > '9') return false;
            while (p_ < end_ && *p_ >= '0' && *p_ <= '9') ++p_;
        }
        if (!isFloat) {
            const char* dp = neg ? (start + 1) : start;
            const std::uint64_t maxI64 = static_cast<std::uint64_t>(INT64_MAX);
            const std::uint64_t limit = neg ? (maxI64 + 1ULL) : maxI64;
            std::uint64_t acc = 0;
            bool overflow = false;
            while (dp < p_) {
                const std::uint64_t d = static_cast<std::uint64_t>(*dp - '0');
                if (acc > (limit - d) / 10ULL) {
                    overflow = true;
                    break;
                }
                acc = acc * 10ULL + d;
                ++dp;
            }
            if (!overflow) {
                out.type = JsonValue::Type::Int;
                if (neg) {
                    out.intVal = (acc == maxI64 + 1ULL) ? INT64_MIN : -static_cast<std::int64_t>(acc);
                } else {
                    out.intVal = static_cast<std::int64_t>(acc);
                }
                return true;
            }
        }
        out.type = JsonValue::Type::Number;
        return out.strVal.assign(start, static_cast<std::size_t>(p_ - start));
    }

    bool parseValue(JsonValue& out, int depth) noexcept {
        if (depth > kMaxDepth) return false;
        skipWs();
        if (p_ >= end_) return false;
        switch (*p_) {
            case '{': return parseObject(out, depth);
            case '[': return parseArray(out, depth);
            case '"':
                out.type = JsonValue::Type::String;
                return parseString(out.strVal);
            case 't':
                if (!parseLiteral("true", 4)) return false;
                out.type = JsonValue::Type::Bool;
                out.boolVal = true;
                return true;
            case 'f':
                if (!parseLiteral("false", 5)) return false;
                out.type = JsonValue::Type::Bool;
                out.boolVal = false;
                return true;
            case 'n':
                if (!parseLiteral("null", 4)) return false;
                out.type = JsonValue::Type::Null;
                return true;
            default:
                return parseNumber(out);
        }
    }

    bool parseArray(JsonValue& out, int depth) noexcept {
        out.type = JsonValue::Type::Array;
        out.arrVal.clear();
        ++p_;
        skipWs();
        if (p_ < end_ && *p_ == ']') {
            ++p_;
            return true;
        }
        for (;;) {
            JsonValue elem;
            if (!parseValue(elem, depth + 1)) return false;
            if (!out.arrVal.push(std::move(elem))) return false;
            skipWs();
            if (p_ >= end_) return false;
            if (*p_ == ']') {
                ++p_;
                return true;
            }
            if (*p_ != ',') return false;
            ++p_;
        }
    }

    bool parseObject(JsonValue& out, int depth) noexcept {
        out.type = JsonValue::Type::Object;
        out.objVal.clear();
        ++p_;
        skipWs();
        if (p_ < end_ && *p_ == '}') {
            ++p_;
            return true;
        }
        for (;;) {
            skipWs();
            StrBuf key;
            if (!parseString(key)) return false;
            skipWs();
            if (p_ >= end_ || *p_ != ':') return false;
            ++p_;
            JsonValue val;
            if (!parseValue(val, depth + 1)) return false;
            if (!out.objVal.push(JsonKv(std::move(key), std::move(val)))) return false;
            skipWs();
            if (p_ >= end_) return false;
            if (*p_ == '}') {
                ++p_;
                return true;
            }
            if (*p_ != ',') return false;
            ++p_;
        }
    }
};

inline bool parseJsonObject(std::string_view input, JsonValue& root) noexcept {
    JsonParser parser(input);
    return parser.parseRootObject(root);
}

}  // namespace filedo_thin
