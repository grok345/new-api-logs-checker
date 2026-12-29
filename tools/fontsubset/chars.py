chars = set(chr(c) for c in range(0x20, 0x7f))
for hi in range(0xA1, 0xF8):
    for lo in range(0xA1, 0xFF):
        try:
            chars.add(bytes([hi, lo]).decode('gb2312'))
        except UnicodeDecodeError:
            pass
chars.update("·—–→←›‹↑↓≥≤±×✓✗…“”‘’•°％＋－／｜€£¥")
chars.update(chr(c) for c in range(0xA0, 0x100))
open('chars.txt', 'w', encoding='utf-8').write(''.join(sorted(chars)))
print(len(chars))
