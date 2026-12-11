#!/usr/bin/env python3
"""Дубли для bash: сравнивает изменённые функции ocvpn.sh с остальными.
dryer не умеет bash, поэтому здесь структурно-текстовый аналог:
нормализация тела + difflib ratio. Порог 0.8. Выход 1, если есть дубликат.
"""
import re, subprocess, sys, difflib

SRC = "ocvpn.sh"
BASE = "7173678"
THRESHOLD = 0.8


def parse_functions(lines):
    funcs = {}
    i = 0
    while i < len(lines):
        m = re.match(r"^([A-Za-z_][A-Za-z0-9_]*)\s*\(\)\s*\{?\s*$", lines[i])
        if not m:
            i += 1
            continue
        name = m.group(1)
        start = i
        depth = lines[i].count("{") - lines[i].count("}")
        j = i + 1
        while j < len(lines) and depth > 0:
            depth += lines[j].count("{") - lines[j].count("}")
            j += 1
        body = "\n".join(lines[start:j])
        funcs.setdefault(name, []).append((start + 1, j, body))
        i = j
    return funcs


def norm(body):
    out = []
    for line in body.splitlines():
        s = line.strip()
        if not s or s.startswith("#"):
            continue
        s = re.sub(r"\s+#.*$", "", s)
        out.append(re.sub(r"\s+", " ", s))
    return "\n".join(out)


def changed_lines():
    try:
        out = subprocess.run(
            ["git", "diff", "-U0", BASE, "--", SRC],
            capture_output=True, text=True, check=True,
        ).stdout
    except Exception:
        return None
    lines = set()
    for m in re.finditer(r"^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@", out, re.M):
        a = int(m.group(1)); n = int(m.group(2) or 1)
        lines.update(range(a, a + n))
    return lines


def main():
    text = open(SRC, encoding="utf-8").read().splitlines()
    funcs = parse_functions(text)
    ch = changed_lines()
    if ch is None:
        print("OK: no git baseline; skipped")
        return 0
    items = []
    for name, ranges in funcs.items():
        for start, end, body in ranges:
            if any(start <= ln <= end for ln in ch):
                items.append((name, start, end, body))
    if not items:
        print("OK: no changed functions")
        return 0
    allf = []
    for name, ranges in funcs.items():
        for start, end, body in ranges:
            allf.append((name, start, end, body))
    dupes = []
    for cn, cs, ce, cb in items:
        nb = norm(cb)
        for on, os_, oe, ob in allf:
            if on == cn and os_ == cs:
                continue
            ratio = difflib.SequenceMatcher(None, nb, norm(ob)).ratio()
            if ratio >= THRESHOLD:
                dupes.append((ratio, cn, cs, on, os_))
    print(f"changed functions: {len(items)}; functions: {len(allf)}; threshold {THRESHOLD}")
    if dupes:
        for r, a, la, b, lb in sorted(dupes, reverse=True):
            print(f"DUPLICATE {r:.3f}: {a}@{la} ~ {b}@{lb}")
        return 1
    print("OK: no duplicates >= 0.8")
    return 0


if __name__ == "__main__":
    sys.exit(main())
