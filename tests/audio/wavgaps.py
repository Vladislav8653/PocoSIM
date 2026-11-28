#!/usr/bin/env python3
"""wavgaps.py — анализ записи downlink (tinycap): провалы цифровой тишины,
уровень по окнам, клиппинг, (опционально) утечка тона в захват.

    python wavgaps.py long_..._dl.wav [--min-ms 10] [--win 10] [--tone 600]

Без зависимостей; с numpy (pkg install python-numpy) доступен --tone.
Работает и с WAV, у которого tinycap не дописал размер data (убит kill -9).
"""
import argparse
import operator
import re
import struct
import sys
from array import array
from math import log10, sqrt


def read_wav(path):
    with open(path, "rb") as f:
        data = f.read()
    if data[:4] != b"RIFF" or data[8:12] != b"WAVE":
        sys.exit("не RIFF/WAVE файл")
    pos, fmt, pcm = 12, None, None
    while pos + 8 <= len(data):
        cid = data[pos:pos + 4]
        size = struct.unpack("<I", data[pos + 4:pos + 8])[0]
        body = pos + 8
        if cid == b"fmt ":
            afmt, ch, rate, _, _, bits = struct.unpack("<HHIIHH", data[body:body + 16])
            fmt = (afmt, ch, rate, bits)
        elif cid == b"data":
            end = body + size if 0 < size <= len(data) - body else len(data)
            pcm = data[body:end]
            break
        pos = body + size + (size & 1)
    if fmt is None or pcm is None:
        sys.exit("нет fmt/data чанка")
    afmt, ch, rate, bits = fmt
    if afmt not in (1, 0xFFFE) or bits != 16:
        sys.exit(f"нужен PCM s16, а тут format={afmt} bits={bits}")
    pcm = pcm[:len(pcm) - len(pcm) % (2 * ch)]
    if ch > 1:
        a = array("h", pcm)[0::ch]
        pcm = a.tobytes()
    return rate, ch, pcm


def zero_runs(pcm, min_samples):
    """Серии точных нулей длиной >= min_samples: [(start_sample, n_samples)]."""
    runs = []
    rx = re.compile(rb"(?:\x00\x00){%d,}" % min_samples)
    for m in rx.finditer(pcm):
        s, e = m.start(), m.end()
        if s & 1:          # серия началась со старшего байта ненулевого сэмпла
            s += 1
        e -= (e - s) & 1
        n = (e - s) // 2
        if n >= min_samples:
            runs.append((s // 2, n))
    return runs


def dbfs(x):
    return 20 * log10(x / 32768) if x > 0 else -120.0


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("wav")
    ap.add_argument("--min-ms", type=float, default=10, help="мин. длина провала, мс")
    ap.add_argument("--win", type=float, default=10, help="окно таймлайна, с")
    ap.add_argument("--tone", type=float, default=0, help="частота подаваемого тона (проверка эха), Гц")
    ap.add_argument("--list", type=int, default=40, help="сколько провалов показать")
    a = ap.parse_args()

    rate, ch, pcm = read_wav(a.wav)
    samples = array("h", pcm)
    if sys.byteorder != "little":
        samples.byteswap()
    n = len(samples)
    dur = n / rate
    print(f"файл: {a.wav}")
    print(f"формат: {rate} Гц, каналов {ch} (анализ канала 0), {n} сэмплов = {dur:.2f} с")

    peak = max(max(samples, default=0), -min(samples, default=0))
    clip = samples.count(32767) + samples.count(-32768)
    print(f"пик: {dbfs(peak):.1f} dBFS, клиппинг: {clip} сэмплов")

    min_s = max(1, int(rate * a.min_ms / 1000))
    runs = zero_runs(pcm, min_s)
    frame = rate * 20 // 1000
    tol = max(1, rate // 1000)
    total = sum(r[1] for r in runs)
    mult20 = sum(1 for _, k in runs if min(k % frame, frame - k % frame) <= tol)
    print(f"\nпровалы (точные нули) >= {a.min_ms:g} мс: {len(runs)} шт, "
          f"сумма {total * 1000 / rate:.0f} мс ({100 * total / max(n, 1):.2f}%), "
          f"кратных 20 мс: {mult20}")
    for s, k in runs[:a.list]:
        ms = k * 1000 / rate
        print(f"  {s / rate:9.3f} с  {ms:7.1f} мс{'  (x20)' if min(k % frame, frame - k % frame) <= tol else ''}")
    if len(runs) > a.list:
        print(f"  ... ещё {len(runs) - a.list}")

    tone_pow = None
    if a.tone:
        try:
            import numpy as np
            tone_pow = np
        except ImportError:
            print("\n--tone: нужен numpy (pkg install python-numpy) — пропускаю")

    w = max(1, int(rate * a.win))
    print(f"\nтаймлайн (окно {a.win:g} с): RMS dBFS | провалов | мс тишины"
          + (" | тон/соседи дБ" if tone_pow else ""))
    ri = 0
    for i in range(0, n, w):
        seg = samples[i:i + w]
        rms = sqrt(sum(map(operator.mul, seg, seg)) / max(len(seg), 1))
        cnt = ms = 0
        while ri < len(runs) and runs[ri][0] < i + w:
            if runs[ri][0] >= i:
                cnt += 1
                ms += runs[ri][1] * 1000 / rate
            ri += 1
        bar = "#" * max(0, int((dbfs(rms) + 70) / 2))
        extra = ""
        if tone_pow:
            np = tone_pow
            x = np.frombuffer(seg.tobytes(), dtype="<i2").astype(np.float64)
            spec = np.abs(np.fft.rfft(x * np.hanning(len(x)))) ** 2
            res = rate / len(x)
            k = int(round(a.tone / res))
            band = max(1, int(5 / res))
            # средняя мощность на бин в полосе тона (±5 Гц) против соседних полос (25–100 Гц от тона)
            t = spec[max(0, k - band):k + band + 1].mean()
            nb = np.concatenate((spec[max(0, k - 20 * band):max(0, k - 5 * band)],
                                 spec[k + 5 * band:k + 20 * band])).mean()
            extra = f" | {10 * log10((t + 1e-12) / (nb + 1e-12)):+6.1f}"
        print(f"  {i / rate:7.0f} с  {dbfs(rms):6.1f} | {cnt:4d} | {ms:6.0f}{extra}  {bar}")


if __name__ == "__main__":
    main()
