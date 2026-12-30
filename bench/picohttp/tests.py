# Turns expected.txt (what the original parser returned for each case of its
# own test.c) into Blaise test blocks.
import sys

def arr(hexs):
    return "[" + ", ".join("0x%s" % hexs[i:i + 2].upper() for i in range(0, len(hexs), 2)) + "]"

def span(at, n):
    return "Span { at: %d, len: %d }" % (max(int(at), 0), int(n))

cases = {"request": [], "response": [], "headers": []}
for line in open(sys.argv[1]):
    f = line.rstrip("\n").split("\t")
    cases[f[0]].append(f)

out = []
def block(title, lines):
    # A test body holds at most 60 lines.
    part = 0
    for i in range(0, len(lines), 54):
        part += 1
        name = title if len(lines) <= 54 else "%s (%d)" % (title, part)
        out.append('test "%s" {' % name)
        out.extend("  " + l for l in lines[i:i + 54])
        out.append("}")
        out.append("")

for kind in ("request", "response", "headers"):
    good, bad = [], []
    n = 0
    for f in cases[kind]:
        _, note, last, hexs, res = f[:5]
        r = res.split()
        code = int(r[0])
        if code <= 0:
            bad.append("expect %s_code(%s, last_len: %s) == %d // %s" % (kind, arr(hexs), last, code, note))
            continue
        n += 1
        v = "r%d" % n
        good.append("let %s = parse_%s(%s, last_len: %s, headers) else fail // %s" % (v, kind, arr(hexs), last, note))
        if kind == "request":
            good.append("expect %s == (Request { method: %s, path: %s, minor: %s, size: %d })" % (v, span(r[1], r[2]), span(r[3], r[4]), r[5], code))
        elif kind == "response":
            good.append("expect %s == (Response { minor: %s, status: %s, message: %s, size: %d })" % (v, r[1], r[2], span(r[3], r[4]), code))
        else:
            good.append("expect %s == %d" % (v, code))
        h = f[5].split()
        good.append("expect headers.len == %s" % h[0])
        for k in range(int(h[0])):
            a = h[1 + 4 * k: 5 + 4 * k]
            good.append("expect headers[%d] == (Header { name: %s, value: %s })" % (k, span(a[0], a[1]), span(a[2], a[3])))
    plural = {"request": "requests", "response": "responses", "headers": "header blocks"}[kind]
    block("%s the original accepts" % plural, ["var headers: List[Header, max 64]"] + good)
    block("%s the original turns down" % plural, bad)
open(sys.argv[2], "w").write("\n".join(out).rstrip("\n") + "\n")
print(len(out), "lines")
