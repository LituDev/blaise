// codeplea/tinyexpr against the Blaise port in examples/tinyexpr.
extern "C" {
#include "tinyexpr.h"
}

#include <cmath>
#include <cstring>
#include <memory>
#include <string>

#include "../bench.hpp"
#include "bzexpr.cpp"

namespace e = m_expr__calc;
using Text = bz::List<std::uint8_t, 65535>;
using Names = bz::List<bz::Text<16>, 16>;
using Regs = bz::Array<double, 1024>;

static bool same(double a, double b) { return std::memcmp(&a, &b, 8) == 0 || (std::isnan(a) && std::isnan(b)); }

static auto text = std::make_unique<Text>();
static void set(const std::string& s) {
  text->len = s.size();
  std::memcpy(text->data, s.data(), s.size());
}

static std::string random_expr(bench::Random& r, int depth) {
  static const char* const atoms[] = {"a", "b", "1", "2.5", ".5", "3e2", "1e-3", "0x1F", "pi", "e()", "pi ()", "7", "0", "12.25", "1e400", "6"};
  static const char* const ops[] = {"+", "-", "*", "/", "^", "%", "<", "<=", ">", ">=", "==", "!=", "&&", "||", " + ", " * "};
  static const char* const one[] = {"abs", "acos", "asin", "atan", "ceil", "cos", "cosh", "exp", "fac", "floor", "ln", "log", "log10", "sin", "sinh", "sqrt", "tan", "tanh"};
  static const char* const two[] = {"atan2", "ncr", "npr", "pow"};
  const std::uint32_t k = r.next() % 12;
  if (depth <= 0 || k < 3) return atoms[r.next() % 16];
  if (k < 7) return random_expr(r, depth - 1) + ops[r.next() % 16] + random_expr(r, depth - 1);
  if (k == 7) return "(" + random_expr(r, depth - 1) + (r.next() % 4 == 0 ? "," + random_expr(r, depth - 1) : "") + ")";
  if (k == 8) return std::string(one[r.next() % 18]) + "(" + random_expr(r, depth - 1) + ")";
  if (k == 9) return std::string(one[r.next() % 18]) + " " + random_expr(r, depth - 1);
  if (k == 10) return std::string(two[r.next() % 4]) + "(" + random_expr(r, depth - 1) + "," + random_expr(r, depth - 1) + ")";
  static const char* const pre[] = {"-", "+", "!", "--", "!-", "-!", "!!", "-!!"};
  return pre[r.next() % 8] + random_expr(r, depth - 1);
}

int main() {
  double a = 0, b = 0;
  const te_variable vars[] = {{"a", &a, 0, nullptr}, {"b", &b, 0, nullptr}};
  Names names;
  names.push(bz::Text<16>(std::string_view("a")));
  names.push(bz::Text<16>(std::string_view("b")));
  auto prog = std::make_unique<e::Program_>();
  auto regs = std::make_unique<Regs>();
  bench::Random r{31337};
  int good = 0, bad = 0, places = 0;
  for (int i = 0; i < 300000; i++) {
    std::string s = random_expr(r, static_cast<int>(r.next() % 7));
    if (r.next() % 3 == 0)
      for (std::uint32_t k = 1 + r.next() % 3; k > 0 && !s.empty(); k--) {
        const std::size_t at = r.next() % s.size();
        if (r.next() % 2 == 0) s.erase(at, 1); else s[at] = "ab(),+-*/^!=<>&|. 019exp"[r.next() % 24];
      }
    int err = 0;
    te_expr* t = te_compile(s.c_str(), vars, 2, &err);
    set(s);
    auto got = e::f_compile(*text, names, *prog, *regs);
    if (got.ok() != (t != nullptr)) { std::printf("%s: %d\n", s.c_str(), err); bench::die("one refuses what the other takes"); }
    if (t == nullptr) {
      bad++;
      if (got.err().v.index() == 0 && std::get<0>(std::get<0>(got.err().v)) == err) places++;
      continue;
    }
    good++;
    for (int k = 0; k < 3; k++) {
      a = regs->data[0] = static_cast<double>(r.next() % 2000) / 64 - 10;
      b = regs->data[1] = static_cast<double>(r.next() % 9) - 4;
      const double x = te_eval(t), y = e::f_eval(*prog, *regs);
      if (!same(x, y)) { std::printf("%s with a=%g b=%g: %.17g, %.17g\n", s.c_str(), a, b, x, y); bench::die("the values differ"); }
    }
    te_free(t);
  }
  std::printf("same values for %d expressions; %d refused by both, %d at the same place\n", good, bad, places);

  // The expressions of the original's benchmark.c, and compiling them.
  static const char* const exprs[] = {"a+5", "5+a+5", "abs(a+5)", "sqrt(a^1.5+a^2.5)", "a+(5*2)", "(a+5)*2", "(1/(a+1)+2/(a+2)+3/(a+3))"};
  const int n = 200000;
  for (const char* s : exprs) {
    te_expr* t = te_compile(s, vars, 2, nullptr);
    set(s);
    if (!e::f_compile(*text, names, *prog, *regs).ok()) bench::die(s);
    bench::compare((std::string("eval ") + s).c_str(), n, "M/s",
        [&] { double d = 0; for (int i = 0; i < n; i++) { a = i; d += te_eval(t); } bench::keep(d); },
        [&] { double d = 0; for (int i = 0; i < n; i++) { regs->data[0] = i; d += e::f_eval(*prog, *regs); } bench::keep(d); });
    te_free(t);
  }
  bench::compare("compile all seven", 7 * 3000, "M/s",
      [&] { for (int i = 0; i < 3000; i++) for (const char* s : exprs) { te_expr* t = te_compile(s, vars, 2, nullptr); bench::keep(t); te_free(t); } },
      [&] { for (int i = 0; i < 3000; i++) for (const char* s : exprs) { set(s); (void)e::f_compile(*text, names, *prog, *regs); bench::keep(*prog); } });
}
