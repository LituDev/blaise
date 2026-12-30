// Benchmark and differential test: the original picohttpparser against its
// Blaise port in bench/ports/picohttp. Built by bench/picohttp/run.sh.
//
//   bench [ROUNDS]        times both on the same requests, in the same memory
//   bench fuzz N [SEED]   feeds N mutated inputs to both and compares all
//                         they return
//
// Both parsers read the very same bytes: the requests sit in the port's
// buffers and the original is handed pointers into them. Each call goes
// through a function that is not inlined, so neither parser is specialised
// for the loop around it. Every parsed field goes into a checksum, and the
// two must agree.

#include <algorithm>
#include <chrono>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <vector>

extern "C" {
#include "picohttpparser.h"
}
#include "picohttp.cpp"

namespace b = m_http__parser;
using Buf = bz::List<std::uint8_t, 65535>;
using Headers = bz::List<b::Header_, 64>;

namespace {

constexpr std::size_t kMaxHeaders = 64;

// What a parser returned, in one shape for both.
struct Out {
  int code = 0;  // bytes parsed, -1 invalid, -2 partial
  std::uint32_t f[6] = {0, 0, 0, 0, 0, 0};
  std::uint32_t n = 0;
  std::uint32_t h[kMaxHeaders][4];

  std::uint64_t sum() const {
    std::uint64_t s = static_cast<std::uint64_t>(static_cast<std::int64_t>(code));
    for (std::uint32_t v : f) s = s * 31 + v;
    s = s * 31 + n;
    for (std::uint32_t i = 0; i < n; i++)
      for (std::uint32_t v : h[i]) s = s * 31 + v;
    return s;
  }
  bool same(const Out& o) const {
    if (code != o.code) return false;
    if (code <= 0) return true;
    if (std::memcmp(f, o.f, sizeof f) != 0 || n != o.n) return false;
    return n == 0 || std::memcmp(h, o.h, n * sizeof h[0]) == 0;
  }
};

enum class Kind { Request, Response, Headers };

void ref_headers(const char* base, const phr_header* h, std::size_t n, Out& o) {
  o.n = static_cast<std::uint32_t>(n);
  for (std::size_t i = 0; i < n; i++) {
    // A continuation line has no name: the port gives it a span of 0, 0.
    o.h[i][0] = h[i].name_len == 0 ? 0 : static_cast<std::uint32_t>(h[i].name - base);
    o.h[i][1] = static_cast<std::uint32_t>(h[i].name_len);
    o.h[i][2] = static_cast<std::uint32_t>(h[i].value - base);
    o.h[i][3] = static_cast<std::uint32_t>(h[i].value_len);
  }
}

__attribute__((noinline)) void run_ref(Kind kind, const Buf& in, std::size_t last_len, Out& o) {
  const char* s = reinterpret_cast<const char*>(in.data);
  phr_header h[kMaxHeaders];
  std::size_t n = kMaxHeaders;
  const char* a = nullptr;
  const char* c = nullptr;
  std::size_t al = 0, cl = 0;
  int minor = 0, status = 0;
  o.n = 0;
  if (kind == Kind::Request) {
    o.code = phr_parse_request(s, in.len, &a, &al, &c, &cl, &minor, h, &n, last_len);
    if (o.code <= 0) return;
    o.f[0] = static_cast<std::uint32_t>(a - s);
    o.f[1] = static_cast<std::uint32_t>(al);
    o.f[2] = static_cast<std::uint32_t>(c - s);
    o.f[3] = static_cast<std::uint32_t>(cl);
    o.f[4] = static_cast<std::uint32_t>(minor);
    o.f[5] = 0;
  } else if (kind == Kind::Response) {
    o.code = phr_parse_response(s, in.len, &minor, &status, &a, &al, h, &n, last_len);
    if (o.code <= 0) return;
    o.f[0] = static_cast<std::uint32_t>(a - s);
    o.f[1] = static_cast<std::uint32_t>(al);
    o.f[2] = static_cast<std::uint32_t>(status);
    o.f[3] = 0;
    o.f[4] = static_cast<std::uint32_t>(minor);
    o.f[5] = 0;
  } else {
    o.code = phr_parse_headers(s, in.len, h, &n, last_len);
    if (o.code <= 0) return;
    std::memset(o.f, 0, sizeof o.f);
  }
  ref_headers(s, h, n, o);
}

void port_headers(const Headers& h, Out& o) {
  o.n = static_cast<std::uint32_t>(h.len);
  for (std::size_t i = 0; i < h.len; i++) {
    o.h[i][0] = h.data[i].name_.at_;
    o.h[i][1] = h.data[i].name_.len_;
    o.h[i][2] = h.data[i].value_.at_;
    o.h[i][3] = h.data[i].value_.len_;
  }
}

int code_of(b::HttpError_ e) { return e == b::HttpError_::Partial_ ? -2 : -1; }

__attribute__((noinline)) void run_port(Kind kind, const Buf& in, std::size_t last_len, Out& o) {
  Headers h;
  const auto last = static_cast<std::uint16_t>(last_len);
  o.n = 0;
  if (kind == Kind::Request) {
    auto r = b::f_parse_request(in, last, h);
    if (!r.ok()) {
      o.code = code_of(r.err());
      return;
    }
    o.code = r.val().size_;
    o.f[0] = r.val().method_.at_;
    o.f[1] = r.val().method_.len_;
    o.f[2] = r.val().path_.at_;
    o.f[3] = r.val().path_.len_;
    o.f[4] = r.val().minor_;
    o.f[5] = 0;
  } else if (kind == Kind::Response) {
    auto r = b::f_parse_response(in, last, h);
    if (!r.ok()) {
      o.code = code_of(r.err());
      return;
    }
    o.code = r.val().size_;
    o.f[0] = r.val().message_.at_;
    o.f[1] = r.val().message_.len_;
    o.f[2] = r.val().status_;
    o.f[3] = 0;
    o.f[4] = r.val().minor_;
    o.f[5] = 0;
  } else {
    auto r = b::f_parse_headers(in, last, h);
    if (!r.ok()) {
      o.code = code_of(r.err());
      return;
    }
    o.code = r.val();
    std::memset(o.f, 0, sizeof o.f);
  }
  port_headers(h, o);
}

struct Rng {
  std::uint64_t s;
  std::uint32_t next() {
    s = s * 6364136223846793005ULL + 1442695040888963407ULL;
    return static_cast<std::uint32_t>(s >> 33);
  }
  std::uint32_t below(std::uint32_t n) { return next() % n; }
};

// The request of the original's bench.c.
const char kUpstream[] =
    "GET /wp-content/uploads/2010/03/hello-kitty-darth-vader-pink.jpg HTTP/1.1\r\n"
    "Host: www.kittyhell.com\r\n"
    "User-Agent: Mozilla/5.0 (Macintosh; U; Intel Mac OS X 10.6; ja-JP-mac; rv:1.9.2.3) Gecko/20100401 Firefox/3.6.3 "
    "Pathtraq/0.9\r\n"
    "Accept: text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8\r\n"
    "Accept-Language: ja,en-us;q=0.7,en;q=0.3\r\n"
    "Accept-Encoding: gzip,deflate\r\n"
    "Accept-Charset: Shift_JIS,utf-8;q=0.7,*;q=0.7\r\n"
    "Keep-Alive: 115\r\n"
    "Connection: keep-alive\r\n"
    "Cookie: wp_ozh_wsa_visits=2; wp_ozh_wsa_visit_lasttime=xxxxxxxxxx; "
    "__utma=xxxxxxxxx.xxxxxxxxxx.xxxxxxxxxx.xxxxxxxxxx.xxxxxxxxxx.x; "
    "__utmz=xxxxxxxxx.xxxxxxxxxx.x.x.utmccn=(referral)|utmcsr=reader.livedoor.com|utmcct=/reader/|utmcmd=referral\r\n"
    "\r\n";

const char* const kMethods[] = {"GET", "POST", "PUT", "DELETE", "OPTIONS", "HEAD"};
const char* const kNames[] = {"Host",          "User-Agent",    "Accept",        "Accept-Language", "Accept-Encoding",
                              "Connection",    "Cookie",        "Referer",       "Content-Type",    "Content-Length",
                              "Authorization", "Cache-Control", "X-Request-Id",  "If-None-Match",   "Origin",
                              "X-Forwarded-For"};

std::string text(Rng& r, std::size_t n, const char* alphabet) {
  const std::size_t k = std::strlen(alphabet);
  std::string s;
  for (std::size_t i = 0; i < n; i++) s += alphabet[r.below(static_cast<std::uint32_t>(k))];
  return s;
}

// A well-formed request: a method, a target of 1 to 120 bytes, 0 to 24
// headers with values of 0 to 200 bytes.
std::string request(Rng& r) {
  std::string s = kMethods[r.below(6)];
  s += " /" + text(r, r.below(120), "abcdefghijklmnopqrstuvwxyz0123456789-_./?=&%") + " HTTP/1.";
  s += r.below(2) != 0 ? "1\r\n" : "0\r\n";
  const std::uint32_t n = r.below(25);
  for (std::uint32_t i = 0; i < n; i++) {
    s += kNames[r.below(16)];
    s += ": " + text(r, r.below(201), "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 ;=,/()-_.*+") + "\r\n";
  }
  return s + "\r\n";
}

std::string response(Rng& r) {
  std::string s = "HTTP/1.";
  s += r.below(2) != 0 ? "1 " : "0 ";
  s += std::to_string(100 + r.below(500)) + " " + text(r, r.below(24), "abcdefghijklmnopqrstuvwxyz ") + "\r\n";
  const std::uint32_t n = r.below(8);
  for (std::uint32_t i = 0; i < n; i++) {
    s += kNames[r.below(16)];
    s += ": " + text(r, r.below(60), "abcdefghijklmnopqrstuvwxyz0123456789 ;=,/") + "\r\n";
  }
  return s + "\r\n";
}

void fill(Buf& buf, const std::string& s) {
  buf.len = std::min<std::size_t>(s.size(), 65535);
  std::memcpy(buf.data, s.data(), buf.len);
}

double now_s() {
  return std::chrono::duration<double>(std::chrono::steady_clock::now().time_since_epoch()).count();
}

double median(std::vector<double> v) {
  std::sort(v.begin(), v.end());
  return v[v.size() / 2];
}

void show(const char* who, const Out& o) {
  std::printf("  %-8s code=%d", who, o.code);
  if (o.code > 0) {
    std::printf(" fields=%u,%u,%u,%u,%u headers=%u:", o.f[0], o.f[1], o.f[2], o.f[3], o.f[4], o.n);
    for (std::uint32_t i = 0; i < o.n; i++) std::printf(" [%u+%u %u+%u]", o.h[i][0], o.h[i][1], o.h[i][2], o.h[i][3]);
  }
  std::printf("\n");
}

// The bytes a mutation likes to put in: the ones the grammar turns on.
const std::uint8_t kSpecial[] = {'\r', '\n', ' ', '\t', ':', 0x00, 0x7F, 0x80, 0xFF, '/', 'H', '1', '.', '{', '|', '~', 0x1B};

void mutate(Rng& r, std::string& s) {
  const std::uint32_t times = r.below(5);
  for (std::uint32_t t = 0; t < times; t++) {
    const std::uint32_t op = r.below(6);
    if (s.empty()) {
      s += static_cast<char>(kSpecial[r.below(sizeof kSpecial)]);
      continue;
    }
    const std::size_t at = r.below(static_cast<std::uint32_t>(s.size()));
    if (op == 0) {
      s[at] = static_cast<char>(kSpecial[r.below(sizeof kSpecial)]);
    } else if (op == 1) {
      s[at] = static_cast<char>(r.below(256));
    } else if (op == 2) {
      s.erase(at, 1 + r.below(8));
    } else if (op == 3) {
      s.insert(at, 1, static_cast<char>(kSpecial[r.below(sizeof kSpecial)]));
    } else if (op == 4) {
      s.resize(at);
    } else {
      s.insert(at, s.substr(at, 1 + r.below(16)));
    }
  }
}

int fuzz(std::uint64_t n, std::uint64_t seed) {
  Rng r{seed};
  Buf* buf = new Buf();
  Out a, c;
  std::uint64_t bad = 0, accepted = 0, partial = 0;
  for (std::uint64_t i = 0; i < n; i++) {
    const Kind kind = static_cast<Kind>(r.below(3));
    std::string s = kind == Kind::Response ? response(r) : request(r);
    if (kind == Kind::Headers) s.erase(0, s.find('\n') + 1);
    mutate(r, s);
    fill(*buf, s);
    // The original reads before the buffer when last_len is past its end.
    const std::size_t last = r.below(4) == 0 ? r.below(static_cast<std::uint32_t>(buf->len + 1)) : 0;
    run_ref(kind, *buf, last, a);
    run_port(kind, *buf, last, c);
    accepted += a.code > 0 ? 1 : 0;
    partial += a.code == -2 ? 1 : 0;
    if (!a.same(c)) {
      if (bad++ < 5) {
        std::printf("mismatch on input %llu (kind %d, last_len %zu, %zu bytes):\n  ",
                    static_cast<unsigned long long>(i), static_cast<int>(kind), last, buf->len);
        for (std::size_t k = 0; k < buf->len; k++) std::printf("%02x", buf->data[k]);
        std::printf("\n");
        show("original", a);
        show("blaise", c);
      }
    }
  }
  std::printf("%llu inputs: %llu accepted, %llu partial, %llu invalid; %llu mismatches\n",
              static_cast<unsigned long long>(n), static_cast<unsigned long long>(accepted),
              static_cast<unsigned long long>(partial), static_cast<unsigned long long>(n - accepted - partial),
              static_cast<unsigned long long>(bad));
  delete buf;
  return bad == 0 ? 0 : 1;
}

struct Timing {
  double ref = 0, port = 0;
};

// Times `reps` passes over the buffers for each parser, the two in turn,
// and gives the median seconds of a pass.
Timing time_both(const std::vector<Buf>& bufs, int rounds, int reps, std::uint64_t& sum_ref, std::uint64_t& sum_port) {
  std::vector<double> tr, tp;
  Out o;
  for (int round = 0; round < rounds; round++) {
    double t = now_s();
    for (int rep = 0; rep < reps; rep++)
      for (const Buf& buf : bufs) {
        run_ref(Kind::Request, buf, 0, o);
        sum_ref += o.sum();
      }
    tr.push_back((now_s() - t) / reps);
    t = now_s();
    for (int rep = 0; rep < reps; rep++)
      for (const Buf& buf : bufs) {
        run_port(Kind::Request, buf, 0, o);
        sum_port += o.sum();
      }
    tp.push_back((now_s() - t) / reps);
  }
  return Timing{median(tr), median(tp)};
}

void report(const char* what, const std::vector<Buf>& bufs, int rounds, int reps) {
  std::size_t bytes = 0;
  for (const Buf& buf : bufs) bytes += buf.len;
  std::uint64_t sr = 0, sp = 0;
  const Timing t = time_both(bufs, rounds, reps, sr, sp);
  if (sr != sp) {
    std::printf("%s: checksums differ: the port does not parse as the original\n", what);
    std::exit(1);
  }
  const double n = static_cast<double>(bufs.size());
  std::printf("%s: %zu requests, %zu bytes, checksums identical\n", what, bufs.size(), bytes);
  std::printf("  %-9s %10s %10s\n", "impl", "ns/request", "MB/s");
  std::printf("  %-9s %10.1f %10.0f\n", "original", t.ref / n * 1e9, static_cast<double>(bytes) / 1e6 / t.ref);
  std::printf("  %-9s %10.1f %10.0f\n", "blaise", t.port / n * 1e9, static_cast<double>(bytes) / 1e6 / t.port);
}

}  // namespace

int main(int argc, char** argv) {
  if (argc > 1 && std::strcmp(argv[1], "fuzz") == 0) {
    const std::uint64_t n = argc > 2 ? std::strtoull(argv[2], nullptr, 10) : 1000000ULL;
    const std::uint64_t seed = argc > 3 ? std::strtoull(argv[3], nullptr, 10) : 1ULL;
    return fuzz(n, seed);
  }
  const int rounds = argc > 1 ? std::atoi(argv[1]) : 9;

  std::vector<Buf>* one = new std::vector<Buf>(1);
  fill((*one)[0], std::string(kUpstream, sizeof kUpstream - 1));
  report("the request of the original's bench.c", *one, rounds, 200000);

  Rng r{7};
  std::vector<Buf>* many = new std::vector<Buf>(256);
  for (Buf& buf : *many) fill(buf, request(r));
  report("256 generated requests", *many, rounds, 1000);

  delete one;
  delete many;
  return 0;
}
