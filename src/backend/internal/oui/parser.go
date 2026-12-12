package oui

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// IP 紀錄的廠商名稱欄位比 OUI 字典的欄位短，匯入前以較短的欄位為準。
const vendorNameLimit = 150

var ieeeHeader = []string{"Registry", "Assignment", "Organization Name", "Organization Address"}

// ParseOUI 支援專案的二欄／三欄格式與標準 IEEE MA-L、MA-M、MA-S CSV。
func ParseOUI(r io.Reader) ([]Entry, error) {
	return parseOUI(context.Background(), r)
}

func parseOUI(ctx context.Context, r io.Reader) ([]Entry, error) {
	input := bufio.NewReader(r)
	var entries []Entry
	firstRecord := true
	for lineNo := 1; ; lineNo++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line, readErr := input.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, errors.New("無法讀取 OUI 資料檔")
		}
		if lineNo == 1 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			cr := csv.NewReader(strings.NewReader(line))
			cols, err := cr.Read()
			if err != nil {
				return nil, fmt.Errorf("第 %d 行 CSV 格式錯誤", lineNo)
			}
			if len(cols) < 2 {
				return nil, fmt.Errorf("第 %d 行欄位數不足", lineNo)
			}
			if firstRecord && slices.Equal(cols, ieeeHeader) {
				return parseIEEECSV(ctx, input, lineNo)
			}
			// 保留首筆標題，並相容出現在前五個實體行內的舊版自訂標題。
			isHeader := (firstRecord || lineNo <= 5) && strings.EqualFold(strings.TrimSpace(cols[0]), "prefix")
			if !isHeader {
				entry, err := parseCustomEntry(cols, lineNo)
				if err != nil {
					return nil, err
				}
				entries = append(entries, entry)
			}
			firstRecord = false
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}

	if len(entries) == 0 {
		return nil, errors.New("OUI 資料檔不含任何有效項目")
	}
	return entries, nil
}

func parseCustomEntry(cols []string, lineNo int) (Entry, error) {
	// 允許既有的 MAC 分隔符，但不能從任意文字中擷取看似有效的前綴。
	prefix := strings.Map(func(r rune) rune {
		switch r {
		case ':', '-', '.', ' ', '\t':
			return -1
		default:
			return r
		}
	}, cols[0])
	if (len(prefix) != 6 && len(prefix) != 7 && len(prefix) != 9) || !isASCIIHex(prefix) {
		return Entry{}, fmt.Errorf("第 %d 行前綴格式無效", lineNo)
	}

	bitLen := len(prefix) * 4
	vendor := cols[1]
	if len(cols) >= 3 {
		declared, err := strconv.Atoi(strings.TrimSpace(cols[1]))
		if err != nil || declared != bitLen {
			return Entry{}, fmt.Errorf("第 %d 行位元長度與前綴不符（須為 24、28 或 36）", lineNo)
		}
		// 舊三欄格式也接受廠商名稱中未加引號的逗號。
		vendor = strings.Join(cols[2:], ",")
	}
	vendor = strings.TrimSpace(vendor)
	if !validVendorName(vendor) {
		return Entry{}, invalidVendorName(lineNo)
	}
	return Entry{Prefix: strings.ToUpper(prefix), PrefixLength: bitLen, VendorName: vendor}, nil
}

func parseIEEECSV(ctx context.Context, r io.Reader, headerLine int) ([]Entry, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = len(ieeeHeader)
	type assignment struct {
		line  int
		names map[string]struct{}
	}
	assignments := make(map[string]assignment)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cols, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var parseErr *csv.ParseError
			if errors.As(err, &parseErr) {
				return nil, fmt.Errorf("第 %d 行起的 IEEE CSV 格式錯誤（應為四欄）", headerLine+parseErr.StartLine)
			}
			return nil, errors.New("無法讀取 OUI 資料檔")
		}
		lineNo, _ := cr.FieldPos(0)
		lineNo += headerLine
		var width int
		switch cols[0] {
		case "MA-L":
			width = 6
		case "MA-M":
			width = 7
		case "MA-S":
			width = 9
		default:
			return nil, fmt.Errorf("第 %d 行的登錄類別無效（須為 MA-L、MA-M 或 MA-S）", lineNo)
		}
		if len(cols[1]) != width || !isASCIIHex(cols[1]) {
			return nil, fmt.Errorf("第 %d 行的指派前綴必須為該登錄類別所需的 %d 位 ASCII 十六進位數字", lineNo, width)
		}
		if !utf8.ValidString(cols[3]) {
			return nil, fmt.Errorf("第 %d 行的地址欄位必須為 UTF-8", lineNo)
		}
		// 對齊離線工具的 Python str.strip()，包括四個 ASCII 分隔控制字元。
		vendor := strings.TrimFunc(cols[2], func(r rune) bool {
			return unicode.IsSpace(r) || (r >= '\x1c' && r <= '\x1f')
		})
		if strings.ContainsAny(cols[2], "\r\n\x00") || !validVendorName(vendor) {
			return nil, invalidVendorName(lineNo)
		}

		// 保留前導零；驗證過的字串長度就是指派長度的一部分，不同長度不會合併。
		prefix := strings.ToUpper(cols[1])
		group, ok := assignments[prefix]
		if !ok {
			group = assignment{line: lineNo, names: make(map[string]struct{})}
			// CSV 欄位共用同一筆記錄的字串，只保留前綴與名稱，不讓地址一直留在記憶體。
			assignments[strings.Clone(prefix)] = group
		}
		if _, ok := group.names[vendor]; !ok {
			group.names[strings.Clone(vendor)] = struct{}{}
		}
	}
	if len(assignments) == 0 {
		return nil, errors.New("OUI 資料檔不含任何 IEEE 指派項目")
	}

	// 沿用離線 MA-L 轉檔的排序規則：前綴與同前綴的相異名稱都排序，名稱以「 / 」串接。
	entries := make([]Entry, 0, len(assignments))
	for _, prefix := range slices.Sorted(maps.Keys(assignments)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		group := assignments[prefix]
		names := make([]string, 0, len(group.names))
		for name := range group.names {
			names = append(names, name)
		}
		slices.Sort(names)
		vendor := strings.Join(names, " / ")
		if !validVendorName(vendor) {
			return nil, invalidVendorName(group.line)
		}
		entries = append(entries, Entry{Prefix: prefix, PrefixLength: len(prefix) * 4, VendorName: vendor})
	}
	return entries, nil
}

func isASCIIHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' {
			continue
		}
		return false
	}
	return true
}

func validVendorName(s string) bool {
	return s != "" && utf8.ValidString(s) && !strings.ContainsAny(s, "\r\n\x00") && utf8.RuneCountInString(s) <= vendorNameLimit
}

func invalidVendorName(line int) error {
	return fmt.Errorf("第 %d 行的廠商名稱必須是非空的 UTF-8 文字，不得含換行或 NUL，且至多 %d 字元", line, vendorNameLimit)
}
