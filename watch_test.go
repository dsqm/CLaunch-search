package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
)

// utf16leBOM 把字符串编码为带 BOM 的 UTF-16LE（CLaunch.ini 的真实格式）。
func utf16leBOM(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := []byte{0xFF, 0xFE}
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return b
}

// mkFNI 构造一条 FILE_NOTIFY_INFORMATION 记录（FileNameLength 按字节计、
// NextEntryOffset 4 字节对齐，与内核产出一致）。hasNext 置位时记录链指向
// 下一条（NextEntryOffset = 对齐后长度），否则为 0（链尾）。
func mkFNI(name string, hasNext bool) []byte {
	u := utf16.Encode([]rune(name))
	total := 12 + 2*len(u)
	padded := (total + 3) &^ 3
	b := make([]byte, padded)
	binary.LittleEndian.PutUint32(b[8:], uint32(2*len(u))) // FileNameLength（字节）
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[12+2*i:], uint16(c))
	}
	if hasNext {
		binary.LittleEndian.PutUint32(b[0:], uint32(padded))
	}
	return b
}

// TestFniNames 验证 ReadDirectoryChangesW 缓冲区解析：多条记录链、大小写
// 归一、截断防御（ret 覆盖不到的记录丢弃）。
func TestFniNames(t *testing.T) {
	rec1 := mkFNI("CLaunch.ini", true) // 12+22=34 → 对齐 36
	rec2 := mkFNI("Other.tmp", false)
	buf := append(append([]byte{}, rec1...), rec2...)

	names := fniNames(buf, uint32(len(buf)))
	if len(names) != 2 || names[0] != "claunch.ini" || names[1] != "other.tmp" {
		t.Fatalf("两条记录应全部解析（小写）: %q", names)
	}

	// ret 只覆盖第一条：第二条丢弃，第一条完整保留。
	names = fniNames(buf, uint32(len(rec1)))
	if len(names) != 1 || names[0] != "claunch.ini" {
		t.Fatalf("只覆盖首条时应只返回首条: %q", names)
	}

	// ret 截断在名字中间（12+22=34，ret=32 切进名字区）：该条整体放弃。
	names = fniNames(buf, uint32(len(rec1)-4))
	if len(names) != 0 {
		t.Fatalf("首条被截断时应返回空: %q", names)
	}

	// 空缓冲（无事件）：空结果。
	if names = fniNames(buf, 0); len(names) != 0 {
		t.Fatalf("ret=0 应返回空: %q", names)
	}
}

// TestWatchDirLive 实测 ReadDirectoryChangesW 事件链路：临时目录里改写/原子替换
// CLaunch.ini，watchDir 应在事件后触发 hub。用于验证监控机制在本机可用
// （非 NTFS 卷上 ReadDirectoryChangesW 不生效，此测试可暴露）。
func TestWatchDirLive(t *testing.T) {
	dir := t.TempDir()
	ini := filepath.Join(dir, "CLaunch.ini")
	if err := os.WriteFile(ini, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	hub := &watchHub{sig: make(chan struct{}, 1)}
	go watchDir(dir, true, false, "claunch.ini", "clicons.bin", hub)
	time.Sleep(500 * time.Millisecond) // 等目录句柄建立

	waitTrigger := func() bool {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case <-hub.sig:
				if ini, _ := hub.take(); ini {
					return true
				}
			case <-time.After(50 * time.Millisecond):
			}
		}
		return false
	}

	// 场景1：原地改写（CLaunch 直接写文件的路径）
	if err := os.WriteFile(ini, []byte("yy"), 0644); err != nil {
		t.Fatal(err)
	}
	if !waitTrigger() {
		t.Fatal("原地改写后 3 秒内未触发监控事件（ReadDirectoryChangesW 未生效？）")
	}

	// 场景2：临时文件 + 原子替换（安全保存的路径）
	tmp := filepath.Join(dir, "CLaunch.tmp")
	if err := os.WriteFile(tmp, []byte("zzz"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, ini); err != nil {
		t.Fatal(err)
	}
	if !waitTrigger() {
		t.Fatal("原子替换后 3 秒内未触发监控事件（ReadDirectoryChangesW 未生效？）")
	}

	// 清理：停止监控线程（CancelIoEx 解除阻塞后随 stopped 退出），恢复全局标志
	atomic.StoreInt32(&stopped, 1)
	watchCancelAll()
	time.Sleep(300 * time.Millisecond) // 等监控 goroutine 退出后再复位 stopped
	atomic.StoreInt32(&stopped, 0)
}

// TestLoadSearchDataReload 验证重载管线：同一个 ini 文件改写后能解析出新按钮，
// 且搜索索引（含全名子序列）已重建。
func TestLoadSearchDataReload(t *testing.T) {
	dir := t.TempDir()
	ini := filepath.Join(dir, "CLaunch.ini")
	p := appPaths{Ini: ini, ClaunchExeDir: dir, RunLog: filepath.Join(dir, "RunLog.ini")}
	write := func(body string) {
		if err := os.WriteFile(ini, utf16leBOM(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("[Btn1]\r\nName=Hujik8\r\nFile=C:\\tools\\Hujik8.exe\r\n")
	b1, sc1, err := loadSearchData(p)
	if err != nil {
		t.Fatalf("首次加载: %v", err)
	}
	if len(b1) != 1 || sc1 != 1 || b1[0].Name != "Hujik8" {
		t.Fatalf("首次加载应为 1 个按钮: buttons=%d slot=%d name=%q", len(b1), sc1, b1[0].Name)
	}
	write("[Btn1]\r\nName=Hujik8\r\nFile=C:\\tools\\Hujik8.exe\r\n" +
		"[Btn2]\r\nName=Qtlefg Lkji\r\nFile=C:\\tools\\Qtlefg.exe\r\n")
	b2, sc2, err := loadSearchData(p)
	if err != nil {
		t.Fatalf("重载: %v", err)
	}
	if len(b2) != 2 || sc2 != 2 {
		t.Fatalf("重载后应为 2 个按钮: buttons=%d slot=%d", len(b2), sc2)
	}
	if b2[1].Name != "Qtlefg Lkji" {
		t.Errorf("第二个按钮名称错误: %q", b2[1].Name)
	}
	// 搜索键应已重建：小写名称进 NameKey，qtlefg 是全名子序列
	if !strings.Contains(b2[1].NameKey, "qtlefg lkji") {
		t.Errorf("NameKey 应含小写名称: %q", b2[1].NameKey)
	}
	if !isSubsequence(b2[1].NameKey, "qtlefg") {
		t.Errorf("qtlefg 应是 Qtlefg Lkji 全名子序列")
	}
}
