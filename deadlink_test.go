package main

import (
	"fmt"
	"strings"
	"testing"
)

// appBlobHex 构造一个 AppsFolder 风格的序列化 blob（模拟 CLaunch.ini 里
// Type=00000006 按钮的 File 全文）。AUMID 以 UTF-16LE 内嵌其中，包家族名 /
// 完整包名 / WindowsApps 路径 / 资源路径等噪声串环绕，AUMID 与包名均为
// 虚构 PublisherName，不含任何真实程序数据。
func appBlobHex() string {
	return "14001f809bd434424502f34db7803893943456e1af050000fe0441505053" +
		"ec04080003000000000000008402000031535053284c9f799f394ba8d0e1d42de1d5f3" +
		"6100000011000000001f00000027000000" +
		utf16leHex("Fake.PublisherName_abcdefghijklmnopqrs") + // 包家族名
		"0000000011000000270000000b000000ffff0000110000000e00000000" +
		"130000000200000011000000190000000013000000010000008100000015000000" +
		"001f00000037000000" +
		utf16leHex("Fake.PublisherName_5.0.1263.0_x64__abcdefghijklmnopqrs") + // 完整包名（含版本）
		"000000007d00000005000000001f00000036000000" +
		utf16leHex("Fake.PublisherName_abcdefghijklmnopqrs!Fake.App") + // 目标 AUMID
		"00000000b90000000f000000001f00000054000000" +
		utf16leHex(`C:\Program Files\WindowsApps\Fake.PublisherName_5.0.1263.0_x64__abcdefghijklmnopqrs`) +
		"00001d0000002000000000480000005b695eda9672124092e33c38fa82acbb00000000c901000031535053" +
		"4d0bd48669903c44819a2a54090dccec4d0000000c000000001f0000001d000000" +
		utf16leHex(`Assets\Square150x150Logo.png`) +
		"000000004900000002000000001f0000001b000000" +
		utf16leHex(`Assets\Square44x44Logo.png`) +
		"00000000490000000d000000001f0000001b000000" +
		utf16leHex(`Assets\Wide310x150Logo.png`) +
		"00000000000000003100000031535053b1166d44ad8d7048a748402ea43d788c1500000064000000001500" +
		"0000e90a000000000000000000003d0000003153505330f125b7ef471a10a5f102608c9eebac210000000a" +
		"000000001f00000008000000" +
		utf16leHex("FakeApp") + // 显示名（无 . 与 _，不应被当作 AUMID）
		"000000000000002d00000031535053b377ed0d14c66c45ae5b285b38d7b01b11000000070000000013000000" +
		"00000000000000000000000000000000ab0000002700efbe9d00000031535053b79daeff8d1cff43818c84403a" +
		"a3732d8100000064000000001f00000038000000" +
		utf16leHex("Fake.SystemExperience_abcdefghijklmnopqrs") + // 干扰串：无 !，不应被提取
		"0000000000000000000000000004050000"
}

// extractAUMID：从虚构的 AppsFolder blob（版本号/路径/资源名等噪声环绕）
// 提取出目标 AUMID
func TestExtractAUMID_AppBlob(t *testing.T) {
	got := extractAUMID(appBlobHex())
	want := "Fake.PublisherName_abcdefghijklmnopqrs!Fake.App"
	if got != want {
		t.Fatalf("extractAUMID = %q, want %q", got, want)
	}
}

// extractAUMID：无 AUMID 的 blob（控制面板类等）返回空串
func TestExtractAUMID_NoAUMID(t *testing.T) {
	for _, blob := range []string{"", "0000", "14001f809bd43442"} {
		if got := extractAUMID(blob); got != "" {
			t.Fatalf("blob %q 应返回空串, got %q", blob, got)
		}
	}
}

// extractAUMID：垃圾 "!" 段不误提取——控制面板类快捷方式序列化里偶发的
// 单个 '!'（如性能监视器 blob 里的 =!perfmon 区域）不能当作 AUMID。
func TestExtractAUMID_GarbageBang(t *testing.T) {
	cases := []string{
		"!",                                // 单个 !，family 为空
		"=!perfmon",                        // family 无 . 与 _
		"a!b",                              // family 无 . 与 _
		`C:\Windows\system32\perfmon.msc!`, // 路径类：含 \ 与 :
		"shell:AppsFolder!x",               // 含 :
	}
	for _, s := range cases {
		raw := []byte{}
		for _, r := range s {
			raw = append(raw, byte(r), 0)
		}
		raw = append(raw, 0, 0, 0x11, 0x22) // 终止 + 填充
		if got := extractAUMID(fmtHex(raw)); got != "" {
			t.Fatalf("垃圾段 %q 不应提取出 AUMID, got %q", s, got)
		}
	}
}

// validAUMID：符合包家族格式（family 含 . 与 _，两侧无分隔符，带 !appid）
// 的 AUMID 全部通过（虚构格式样本）
func TestValidAUMID_Formats(t *testing.T) {
	valid := []string{
		"Fake.PublisherName_abcdefghijklmnopqrs!Fake.App",
		"Fake.Store_abcdefghijklmnopqrs!App",
		"Fake.Photos_abcdefghijklmnopqrs!App",
		"Fake.ControlPanel_abcdefghijklmnopqrs!Fake.ControlPanel",
	}
	for _, s := range valid {
		if !validAUMID(s) {
			t.Errorf("格式合法的 AUMID %q 应通过校验", s)
		}
	}
}

// extractAUMID：奇数对齐的 AUMID 也能提取（构造：1 字节前置 + UTF-16 的 AUMID）
func TestExtractAUMID_OddAlign(t *testing.T) {
	aumid := "Test.Package_abcdefghijklm!App"
	// 手工构造：1 字节 0xAA 前置 + AUMID 的 UTF-16LE + 0 终止 + 填充
	raw := []byte{0xAA}
	for _, r := range aumid {
		raw = append(raw, byte(r), 0)
	}
	raw = append(raw, 0, 0, 0x11, 0x22)
	blob := fmtHex(raw)
	if got := extractAUMID(blob); got != aumid {
		t.Fatalf("奇数对齐 extractAUMID = %q, want %q", got, aumid)
	}
}

// appInstalled：伪造的 family 不存在（依赖本机 StateRepository 索引存在；
// 索引在而 family 缺失 = 已卸载）；无 '!' 的串直接判未安装。
func TestAppInstalled(t *testing.T) {
	if appInstalled("Fake.PublisherName_abcdefghijklmnopqrs!Fake.App") {
		t.Error("伪造的 UWP family 不应判定为已安装")
	}
	if appInstalled("no-bang-no-family") {
		t.Error("无 '!' 的 AUMID 应判定为未安装")
	}
}

// fmtHex 把字节转成小写 hex 串（测试辅助）。
func fmtHex(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0xF]
	}
	return string(out)
}

// utf16leHex 把字符串编码成 UTF-16LE 的 hex（测试辅助；仅 ASCII 场景，
// 低字节在前：'F' -> 4600，供 scanAUMID 按两字节小端读回）。
func utf16leHex(s string) string {
	var b strings.Builder
	for _, r := range s {
		fmt.Fprintf(&b, "%02x%02x", r&0xFF, r>>8)
	}
	return b.String()
}
