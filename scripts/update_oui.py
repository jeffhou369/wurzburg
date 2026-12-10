"""從本機 IEEE MA-L CSV 產生可重現的 OUI 快照。"""

import argparse
import csv
import gzip
import hashlib
import io
import os
from pathlib import Path
import re
import sys
import tempfile
from dataclasses import dataclass


IEEE_HEADER = ["Registry", "Assignment", "Organization Name", "Organization Address"]
PREFIX = re.compile(r"[0-9A-Fa-f]{6}")
SHA256 = re.compile(r"[0-9A-Fa-f]{64}")
# csv.reader 的嚴格模式仍接受未加引號欄位內的裸引號；另驗證原始記錄的引號文法。
CSV_FIELD = r'(?:[^",\r\n]*|"(?:[^"]|"")*")'
CSV_RECORD = re.compile(rf"(?:{CSV_FIELD},){{3}}{CSV_FIELD}(?:\r\n|\r|\n)?")
# oui_entries.vendor_name 可容納 200 字元，但 ip_records.vendor_name 只有 150 字元。
VENDOR_LIMIT = 150


class UpdateError(ValueError):
    """可直接回報且不含來源欄位內容的錯誤。"""


@dataclass(frozen=True)
class UpdateReport:
    source_sha256: str
    output_sha256: str
    input_rows: int
    unique_prefixes: int
    duplicate_rows: int
    multi_name_prefixes: int


def build_csv(text):
    source = io.StringIO(text, newline="")
    reader = csv.reader(source, strict=True)
    names_by_prefix = {}
    input_rows = duplicate_rows = 0
    while True:
        line = reader.line_num + 1
        start = source.tell()
        try:
            row = next(reader)
        except StopIteration:
            break
        except csv.Error:
            raise UpdateError(f"第 {line} 行起的 CSV 格式錯誤") from None
        if len(row) != 4:
            raise UpdateError(f"第 {line} 行起的 CSV 記錄必須恰有四欄")
        if not CSV_RECORD.fullmatch(text, start, source.tell()):
            raise UpdateError(f"第 {line} 行起的 CSV 格式錯誤")
        if line == 1:
            if row != IEEE_HEADER:
                raise UpdateError("CSV 標頭不是標準 IEEE MA-L 四欄標頭")
            continue

        registry, assignment, organization, _ = row
        if registry != "MA-L":
            raise UpdateError(f"第 {line} 行的登錄類別必須為 MA-L")
        if not PREFIX.fullmatch(assignment):
            raise UpdateError(f"第 {line} 行的前綴必須為六位 ASCII 十六進位數字")
        # Go 端逐行呼叫 CSV parser，無法讀取跨行的廠商名稱。
        if any(char in organization for char in "\r\n\0"):
            raise UpdateError(f"第 {line} 行的廠商名稱不得含換行或 NUL 字元")
        name = organization.strip()
        if not name:
            raise UpdateError(f"第 {line} 行的廠商名稱不得為空")
        input_rows += 1
        names = names_by_prefix.setdefault(assignment.upper(), set())
        if name in names:
            duplicate_rows += 1
        names.add(name)

    if not input_rows:
        raise UpdateError("CSV 不含任何 MA-L 資料列")

    output = io.StringIO(newline="")
    writer = csv.writer(output, lineterminator="\n")
    writer.writerow(("prefix", "vendor"))
    multi_name_prefixes = 0
    for prefix, names in sorted(names_by_prefix.items()):
        vendor = " / ".join(sorted(names))
        if len(vendor) > VENDOR_LIMIT:
            raise UpdateError(f"前綴 {prefix} 的顯示名稱超過 {VENDOR_LIMIT} 字元")
        multi_name_prefixes += len(names) > 1
        writer.writerow((prefix, vendor))
    return output.getvalue().encode("utf-8"), input_rows, len(names_by_prefix), duplicate_rows, multi_name_prefixes


def replace_output(input_path, output_path, content):
    temporary_path = None
    try:
        try:
            if input_path.samefile(output_path):
                raise UpdateError("輸入與輸出不得指向同一個檔案")
        except FileNotFoundError:
            pass
        # 暫存檔與成品位於同一個目錄，寫入完成後再一次替換成品。
        with tempfile.NamedTemporaryFile(dir=output_path.parent, delete=False) as temporary:
            temporary_path = Path(temporary.name)
            temporary.write(content)
        os.replace(temporary_path, output_path)
        temporary_path = None
    finally:
        if temporary_path is not None:
            temporary_path.unlink(missing_ok=True)


def update_snapshot(input_path, output_path, expect_sha256=None):
    if expect_sha256 is not None and not SHA256.fullmatch(expect_sha256):
        raise UpdateError("預期來源 SHA-256 必須為 64 位 ASCII 十六進位數字")
    try:
        raw_source = input_path.read_bytes()
    except OSError:
        raise UpdateError("無法讀取本機來源 CSV") from None
    source_sha256 = hashlib.sha256(raw_source).hexdigest()
    if expect_sha256 is not None and source_sha256 != expect_sha256.lower():
        raise UpdateError("來源 SHA-256 不符")
    try:
        source = raw_source.decode("utf-8-sig")
    except UnicodeDecodeError:
        raise UpdateError("來源 CSV 必須為 UTF-8") from None

    csv_bytes, input_rows, unique_prefixes, duplicate_rows, multi_name_prefixes = build_csv(source)
    buffer = io.BytesIO()
    with gzip.GzipFile(filename="", fileobj=buffer, mode="wb", compresslevel=9, mtime=0) as compressed:
        compressed.write(csv_bytes)
    artifact = buffer.getvalue()
    output_sha256 = hashlib.sha256(artifact).hexdigest()
    try:
        replace_output(input_path, output_path, artifact)
    except OSError:
        raise UpdateError("無法寫入或替換本機 gzip 成品") from None
    return UpdateReport(source_sha256, output_sha256, input_rows, unique_prefixes, duplicate_rows, multi_name_prefixes)


def main(argv=None):
    parser = argparse.ArgumentParser(add_help=False, description=__doc__)
    parser.add_argument("-h", "--help", action="help", help="顯示使用說明並結束")
    parser.add_argument("--input", type=Path, required=True, metavar="路徑", help="本機 IEEE MA-L 來源 CSV")
    parser.add_argument("--output", type=Path, required=True, metavar="路徑", help="本機輸出 CSV gzip 路徑")
    parser.add_argument("--expect-sha256", metavar="雜湊值", help="比對來源檔案原始位元組的 SHA-256")
    args = parser.parse_args(argv)
    try:
        report = update_snapshot(args.input, args.output, args.expect_sha256)
    except UpdateError as error:
        print(f"轉檔失敗：{error}", file=sys.stderr)
        return 1
    print(f"來源 SHA-256：{report.source_sha256}")
    print(f"成品 SHA-256：{report.output_sha256}")
    print(f"讀取資料列數：{report.input_rows}")
    print(f"唯一前綴數：{report.unique_prefixes}")
    print(f"去除的重複資料列數：{report.duplicate_rows}")
    print(f"多名稱前綴數：{report.multi_name_prefixes}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
