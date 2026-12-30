// kokke/tiny-regex-c against the Blaise port in bench/ports/regex.
extern "C" {
#include "re.h"
}

#include <cstring>
#include <regex>
#include <string>

#include "../bench.hpp"
#include "bzregex.cpp"

namespace x = m_match__regex;
using Vec = bz::Vec<std::uint8_t>;
using Pattern = bz::List<std::uint8_t, 255>;

static void set(Vec& t, const std::string& s) {
  if (!t.reserve(s.size() + 1)) bench::die("memory");
  std::memcpy(t.data, s.data(), s.size());
  t.len = s.size();
}
static bool compile(const std::string& p, x::Regex_& re) {
  Pattern q;
  q.len = p.size();
  std::memcpy(q.data, p.data(), p.size());
  return x::f_compile(q, re).ok();
}

// The original leaves in its static array what the pattern before put there,
// and reads it for an operator out of place: start each from zeros.
static re_t original(const std::string& p) {
  static re_t base = re_compile("a");
  std::memset(static_cast<void*>(base), 0, 30 * 16);
  return re_compile(p.c_str());
}

int main() {
  bench::Random r{4242};
  auto pick = [&](auto& a) { return std::string(a[r.next() % (sizeof a / sizeof a[0])]); };
  static const char* const ones[] = {"a", "b", "c", "x", "1", " ", ".", "\\d", "\\D", "\\w", "\\W", "\\s", "\\S", "\\.", "[ab]", "[^ab]", "[a-c]", "[^a-c1]", "[\\d_]", "[^\\s]", "[\\w-]", "[-a]", "[0-9a-f]", "\\\\"};
  static const char* const times[] = {"", "", "", "*", "+", "?"};
  static const char* const odd[] = {"*", "+", "?", "$", "^", "[", "]", "[]", "[^]", "\\", "-", "[a-", "[^", "**"};
  static const char bytes[] = "aabbccx1290_ \t.-\\]^$A";
  re_t re;
  auto mine = std::make_unique<x::Regex_>();
  Vec t{};
  int checked = 0, found = 0, refused = 0, lengths = 0, wrong = 0;
  for (int i = 0; i < 400000; i++) {
    const bool clean = i % 2 == 0;
    std::string p = r.next() % 6 == 0 ? "^" : "", ecma = p;
    for (std::uint32_t k = r.next() % 6; k > 0; k--) {
      const std::string one = !clean && r.next() % 4 == 0 ? pick(odd) : pick(ones), n = pick(times);
      p += one + n;
      ecma += one + (n == "?" ? "??" : n);
    }
    if (r.next() % 6 == 0) p += "$", ecma += "$";
    // What a lone \ at the end means is left to chance in the original.
    std::size_t slashes = 0;
    while (slashes < p.size() && p[p.size() - 1 - slashes] == '\\') slashes++;
    if (p.size() > 28 || slashes % 2 == 1) continue;
    std::string s;
    // A - between others in a class makes the original forget any other one.
    for (std::uint32_t k = r.next() % 20; k > 0; k--) {
      const char c = bytes[r.next() % (sizeof bytes - 1)];
      s += c == '-' && p.find('[') != std::string::npos ? 'x' : c;
    }
    int len = 0;
    re = original(p);
    const int at = re_matchp(re, s.c_str(), &len);
    set(t, s);
    if (!compile(p, *mine)) {
      if (re != nullptr) { std::printf("%s\n", p.c_str()); bench::die("only the port refuses it"); }
      refused++;
      continue;
    }
    if (re == nullptr) { std::printf("%s\n", p.c_str()); bench::die("only the original refuses it"); }
    const auto m = x::f_search(*mine, t);
    if ((m ? static_cast<int>(m->at_) : -1) != at) {
      std::printf("/%s/ in \"%s\": %d, %d\n", p.c_str(), s.c_str(), at, m ? static_cast<int>(m->at_) : -1);
      bench::die("the places differ");
    }
    checked++;
    if (!m) continue;
    found++;
    if (!clean) continue;
    // The length the original gives counts failed tries too: std::regex, whose
    // ?? is this ?, tells which is right.
    std::smatch sm;
    if (!std::regex_search(s, sm, std::regex(ecma)) || sm.position(0) != at || sm.length(0) != static_cast<long>(m->len_)) {
      std::printf("/%s/ in \"%s\": std::regex %ld+%ld, port %d+%d\n", p.c_str(), s.c_str(), sm.empty() ? -1L : sm.position(0), sm.length(0), at, static_cast<int>(m->len_));
      bench::die("the lengths differ");
    }
    lengths++;
    wrong += len != static_cast<int>(m->len_);
  }
  std::printf("same place for %d searches, %d of them found, and %d patterns refused by both\n", checked, found, refused);
  std::printf("%d lengths are those of std::regex; the original gives %d of them wrong\n", lengths, wrong);

  std::string text;
  for (int i = 0; text.size() < 60000; i++) text += "the service answered in " + std::to_string(i * 37 % 911) + " ms, user_" + std::to_string(i) + " Went Home. ";
  auto time = [&](const char* what, const std::string& p, const std::string& s) {
    set(t, s);
    re = original(p);
    if (!compile(p, *mine)) bench::die("pattern");
    int len;
    const auto m = x::f_search(*mine, t);
    if (re_matchp(re, s.c_str(), &len) != (m ? static_cast<int>(m->at_) : -1)) bench::die(what);
    const int reps = std::max<int>(1, static_cast<int>(200000 / (s.size() + 1)));
    bench::compare(what, double(s.size()) * reps, "MB/s",
        [&] { for (int i = 0; i < reps; i++) { int n = re_matchp(re, s.c_str(), &len); bench::keep(n); } },
        [&] { for (int i = 0; i < reps; i++) { auto n = x::f_search(*mine, t); bench::keep(n); } });
  };
  time("a word at the end", "zebra", text + "zebra");
  time("a number, then a word", "\\d+ zebras?", text + "12 zebra");
  time("a class, repeated", "[A-Z][a-z]+ [A-Z][a-z]+!", text + "Went Home!");
  time("wildcards on a line", "user_.*Home.$", text.substr(0, 72));
  time("an address, anchored", "^\\w+[\\w.]*@\\w+\\.\\w+$", "some.body@example.org");
  static const char* const ps[] = {"\\d+ zebras?", "[A-Z][a-z]+ [A-Z][a-z]+!", "^\\w+[\\w.]*@\\w+\\.\\w+$"};
  Pattern qs[3];
  for (int k = 0; k < 3; k++) qs[k].len = std::strlen(ps[k]), std::memcpy(qs[k].data, ps[k], qs[k].len);
  bench::compare("compile three patterns", 3 * 20000, "M/s",
      [&] { for (int i = 0; i < 20000; i++) for (const char* p : ps) { re = re_compile(p); bench::keep(re); } },
      [&] { for (int i = 0; i < 20000; i++) for (const Pattern& q : qs) { bool ok = x::f_compile(q, *mine).ok(); bench::keep(ok); bench::keep(*mine); } });
}
