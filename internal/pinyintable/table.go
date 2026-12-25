// Package pinyintable 负责拼音源表到二进制索引的编译与读取。
// 运行程序和打包生成器共用这里的格式，避免生成结果与加载端不一致。
package pinyintable

import (
	"bufio"
	"encoding/binary"
	"os"
	"sort"
	"strings"
)

// Magic 是二进制表的格式标识，包含版本前缀。
const Magic = "CLPY1\x00"

// Compile 读取文本表并将其写为二进制表。
//
// 文本表每行格式为 <汉字>\t<码>；第一列必须是单个汉字，第二列必须全为
// ASCII 字符。同一汉字可有多行（全拼、简拼、双拼、多音字），按出现顺序去重。
func Compile(txtPath, binPath string) (map[rune][]string, error) {
	data, err := os.ReadFile(txtPath)
	if err != nil {
		return nil, err
	}
	data = stripBOM(data)

	m := map[rune][]string{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		hz := []rune(fields[0])
		if len(hz) != 1 {
			continue
		}
		code := fields[1]
		if !isASCII(code) {
			continue
		}
		code = strings.ToLower(code)
		r := hz[0]
		dup := false
		for _, c := range m[r] {
			if c == code {
				dup = true
				break
			}
		}
		if !dup {
			m[r] = append(m[r], code)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if err := Encode(binPath, m); err != nil {
		return nil, err
	}
	return m, nil
}

func stripBOM(data []byte) []byte {
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		return data[3:]
	}
	return data
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// Encode 把映射写成二进制：Magic(6) + uint32 条数 + 每条：
// uint32 rune + uint16 码数 + 每码：uint8 长度 + 字节。条目按 rune 升序，保证稳定。
func Encode(path string, m map[rune][]string) error {
	runes := make([]rune, 0, len(m))
	for r := range m {
		runes = append(runes, r)
	}
	sort.Slice(runes, func(i, j int) bool { return runes[i] < runes[j] })

	buf := make([]byte, 0, len(m)*8)
	buf = append(buf, []byte(Magic)...)
	var t [4]byte
	binary.LittleEndian.PutUint32(t[:], uint32(len(runes)))
	buf = append(buf, t[:]...)
	for _, r := range runes {
		binary.LittleEndian.PutUint32(t[:], uint32(r))
		buf = append(buf, t[:]...)
		codes := m[r]
		if len(codes) > 0xFFFF {
			codes = codes[:0xFFFF]
		}
		buf = append(buf, byte(len(codes)>>8), byte(len(codes)))
		for _, c := range codes {
			if len(c) > 0xFF {
				c = c[:0xFF]
			}
			buf = append(buf, byte(len(c)))
			buf = append(buf, c...)
		}
	}
	return os.WriteFile(path, buf, 0644)
}

// Decode 解码二进制表；Magic 不符或数据不完整返回 (nil,false)。
func Decode(data []byte) (map[rune][]string, bool) {
	ml := len(Magic)
	if len(data) < ml+4 || string(data[:ml]) != Magic {
		return nil, false
	}
	d := data[ml:]
	count := int(binary.LittleEndian.Uint32(d[:4]))
	d = d[4:]
	// count 来自外部文件。条目总数上限 0xFFFF，且每项至少 6 字节；
	// 同时拒绝负数，防止损坏数据触发巨量预分配。
	if count < 0 || count > 0xFFFF || count > len(d)/6 {
		return nil, false
	}
	m := make(map[rune][]string, count)
	for i := 0; i < count; i++ {
		if len(d) < 6 {
			return nil, false
		}
		r := rune(binary.LittleEndian.Uint32(d[:4]))
		n := int(d[4])<<8 | int(d[5])
		d = d[6:]
		codes := make([]string, 0, n)
		for j := 0; j < n; j++ {
			if len(d) < 1 {
				return nil, false
			}
			l := int(d[0])
			d = d[1:]
			if len(d) < l {
				return nil, false
			}
			codes = append(codes, string(d[:l]))
			d = d[l:]
		}
		m[r] = codes
	}
	return m, true
}
