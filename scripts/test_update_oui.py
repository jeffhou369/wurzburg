"""以合成 CSV 驗證離線 MA-L 轉檔；不依賴出貨資料。"""

from contextlib import redirect_stderr, redirect_stdout
import csv
import gzip
import hashlib
import io
import os
from pathlib import Path
import tempfile
import unittest

from update_oui import UpdateError, main, update_snapshot


HEADER = "Registry,Assignment,Organization Name,Organization Address\r\n"


class UpdateSnapshotTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.source = self.root / "source.csv"
        self.output = self.root / "snapshot.csv.gz"

    def test_deterministic_sorted_csv_with_multiple_names(self):
        rows = [
            'MA-L,ff001a,"乙公司, ""研發部""","ADDRESS, 第一行\r\n第二行"\r\n',
            'MA-L,70b3d5,合成名稱,ADDRESS2\r\n',
            'MA-L,FF001A,甲公司,ADDRESS3\r\n',
            'MA-L,00000b,其他公司,\r\n',
            'MA-L,ff001A,甲公司,ADDRESS4\r\n',
            'MA-L,FF001A,A 公司,ADDRESS5\r\n',
        ]
        raw = (HEADER + "".join(rows)).encode("utf-8-sig")
        self.source.write_bytes(raw)
        source_digest = hashlib.sha256(raw).hexdigest()
        report = update_snapshot(self.source, self.output, source_digest.upper())
        artifact = self.output.read_bytes()

        other_dir = self.root / "another"
        other_dir.mkdir()
        other_source = other_dir / "renamed.csv"
        other_output = other_dir / "renamed.csv.gz"
        other_source.write_bytes((HEADER + "".join(reversed(rows))).encode("utf-8"))
        os.utime(other_source, (1_000_000, 1_000_000))
        other_report = update_snapshot(other_source, other_output)
        self.assertEqual(artifact, other_output.read_bytes())
        self.assertEqual(artifact[4:8], b"\x00" * 4)
        self.assertEqual(artifact[3] & 0x08, 0)

        contents = gzip.decompress(artifact).decode("utf-8")
        self.assertNotIn("ADDRESS", contents)
        self.assertNotIn("第二行", contents)
        self.assertEqual(list(csv.reader(io.StringIO(contents), strict=True)), [
            ["prefix", "vendor"],
            ["00000B", "其他公司"],
            ["70B3D5", "合成名稱"],
            ["FF001A", 'A 公司 / 乙公司, "研發部" / 甲公司'],
        ])
        self.assertEqual(report.source_sha256, source_digest)
        self.assertNotEqual(report.source_sha256, other_report.source_sha256)
        self.assertEqual(report.output_sha256, hashlib.sha256(artifact).hexdigest())
        self.assertEqual(report.output_sha256, other_report.output_sha256)
        self.assertEqual((report.input_rows, report.unique_prefixes), (6, 3))
        self.assertEqual((report.duplicate_rows, report.multi_name_prefixes), (1, 1))

    def test_invalid_csv_preserves_existing_output(self):
        original = b"existing output"
        self.output.write_bytes(original)
        valid = "MA-L,000001,合成名稱,\r\n"
        cases = [
            ("錯誤標頭", "Registry,Assignment,Organization Address,Organization Name\n" + valid),
            ("空檔案", ""),
            ("只有標頭", HEADER),
            ("缺欄", HEADER + valid + "MA-L,ABCDEF,合成名稱\n"),
            ("多欄", HEADER + valid + "MA-L,ABCDEF,合成名稱,位址,多餘欄\n"),
            ("異類登錄", HEADER + valid + "MA-M,ABCDEF,合成名稱,\n"),
            ("空名稱", HEADER + valid + 'MA-L,ABCDEF,"　 ",\n'),
            ("未閉合引號", HEADER + valid + 'MA-L,ABCDEF,合成名稱,"位址\n'),
            ("裸引號", HEADER + valid + 'MA-L,ABCDEF,合成名稱,位"址\n'),
            ("廠商名稱含換行", HEADER + valid + 'MA-L,ABCDEF,"合成\n名稱",\n'),
            ("空白記錄", HEADER + valid + "\n"),
        ]
        for label, text in cases:
            with self.subTest(label=label):
                self.source.write_bytes(text.encode("utf-8"))
                with self.assertRaises(UpdateError):
                    update_snapshot(self.source, self.output)
                self.assertEqual(self.output.read_bytes(), original)

        self.source.write_bytes(HEADER.encode("utf-8") + b"MA-L,ABCDEF,\xff,\r\n")
        with self.assertRaisesRegex(UpdateError, "UTF-8"):
            update_snapshot(self.source, self.output)
        self.assertEqual(self.output.read_bytes(), original)

    def test_invalid_prefixes_do_not_create_output(self):
        for prefix in ("", "12345", "1234567", "123456789", "ABCDEX", "AB-CD-EF", " ABCDEF", "ＡBCDEF"):
            with self.subTest(prefix=prefix):
                self.source.write_bytes((HEADER + f"MA-L,{prefix},合成名稱,\n").encode("utf-8"))
                with self.assertRaisesRegex(UpdateError, "六位 ASCII"):
                    update_snapshot(self.source, self.output)
                self.assertFalse(self.output.exists())

    def test_vendor_limit_counts_characters_and_includes_separator(self):
        first = "甲" * 73
        second = "乙" * 74
        first_row = f"MA-L,ABCDEF,{first},\n"
        self.source.write_bytes((HEADER + first_row + f"MA-L,ABCDEF,{second},\n").encode("utf-8"))
        update_snapshot(self.source, self.output)
        original = self.output.read_bytes()
        expected = f"prefix,vendor\nABCDEF,{second} / {first}\n"
        self.assertEqual(gzip.decompress(original).decode("utf-8"), expected)

        self.source.write_bytes((HEADER + first_row + f"MA-L,ABCDEF,{second}乙,\n").encode("utf-8"))
        with self.assertRaisesRegex(UpdateError, "150 字元"):
            update_snapshot(self.source, self.output)
        self.assertEqual(self.output.read_bytes(), original)

    def test_bad_pin_and_same_path_preserve_files(self):
        raw = (HEADER + "MA-L,ABCDEF,合成名稱,\n").encode("utf-8")
        self.source.write_bytes(raw)
        self.output.write_bytes(b"existing output")
        for digest, message in (("0" * 64, "SHA-256 不符"), ("not-a-hash", "必須為 64 位")):
            with self.subTest(digest=digest):
                with self.assertRaisesRegex(UpdateError, message):
                    update_snapshot(self.source, self.output, digest)
                self.assertEqual(self.output.read_bytes(), b"existing output")
        with self.assertRaisesRegex(UpdateError, "同一個檔案"):
            update_snapshot(self.source, self.source)
        self.assertEqual(self.source.read_bytes(), raw)

    def test_cli_reports_only_summary_or_safe_error(self):
        args = ["--input", str(self.source), "--output", str(self.output)]
        self.source.write_bytes((HEADER + "MA-L,ABCDEF,合成名稱,ADDRESS_PRIVATE\n").encode("utf-8"))
        stdout = io.StringIO()
        with redirect_stdout(stdout):
            self.assertEqual(main(args), 0)
        self.assertIn("來源 SHA-256：", stdout.getvalue())
        self.assertIn("成品 SHA-256：", stdout.getvalue())
        self.assertIn("讀取資料列數：1", stdout.getvalue())
        self.assertIn("唯一前綴數：1", stdout.getvalue())
        self.assertIn("去除的重複資料列數：0", stdout.getvalue())
        self.assertIn("多名稱前綴數：0", stdout.getvalue())
        self.assertNotIn("ADDRESS_PRIVATE", stdout.getvalue())
        original = self.output.read_bytes()

        self.source.write_bytes((HEADER + "MA-L,INVALID_PRIVATE,合成名稱,ADDRESS_PRIVATE\n").encode("utf-8"))
        stderr = io.StringIO()
        with redirect_stderr(stderr):
            self.assertNotEqual(main(args), 0)
        self.assertIn("第 2 行", stderr.getvalue())
        self.assertNotIn("INVALID_PRIVATE", stderr.getvalue())
        self.assertNotIn("ADDRESS_PRIVATE", stderr.getvalue())
        self.assertEqual(self.output.read_bytes(), original)


if __name__ == "__main__":
    unittest.main()
