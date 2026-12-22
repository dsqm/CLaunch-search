package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 特殊文件夹/商店应用的 File 格式分类（见 claunch.go 的 IsSpecialFolder）：
//   - specialPIDL ：十六进制序列化的 ITEMIDLIST（如 14001f706806...），
//     用 ShellExecuteEx + SEE_MASK_IDLIST 直接启动该 shell 命名空间项。
//   - specialAppID：AppUserModelID（如 Fake.SystemExperience_abcdefghijklmnopqrs!...），
//     用 explorer.exe shell:AppsFolder\... 启动 UWP / 现代应用。
//   - specialOther：既不是纯 hex 也不是含 '!' 的 AppID，兜底按原串 / shell 协议启动。
//   - specialCSIDL：Type 高字节 0x20 的 CSIDL 特殊文件夹（桌面/此电脑/回收站等），
//     File 为空；用 SHGetFolderLocation 取 PIDL 后走 ShellExecuteEx + SEE_MASK_IDLIST。
const (
	specialNone  = 0
	specialPIDL  = 1
	specialAppID = 2
	specialOther = 3
	specialCSIDL = 4
)

// detectSpecialKind 按 File 内容判断特殊按钮的格式。
// 纯十六进制且长度为偶 -> PIDL；含 '!' -> AppUserModelID；否则兜底。
func detectSpecialKind(file string) int {
	s := strings.TrimSpace(file)
	if s == "" {
		return specialNone
	}
	if isHexString(s) && len(s)%2 == 0 {
		return specialPIDL
	}
	if strings.Contains(s, "!") {
		return specialAppID
	}
	return specialOther
}

func isHexString(s string) bool {
	if len(s) == 0 {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// launchSpecial 按 SpecialKind 用对应方式启动 shell 项（不依赖文件系统路径）。
func launchSpecial(b *Button) error {
	switch b.SpecialKind {
	case specialPIDL:
		return launchPIDL(b.File)
	case specialAppID:
		return launchAppID(b.File)
	case specialCSIDL:
		return launchCSIDL(b.CSIDL)
	default:
		// 兜底：当作 shell 协议或原串直接启动（如 shell:、::{CLSID} 等）。
		return shellLaunch("open", b.File, "", "")
	}
}

// shellExecuteInfo 与 Windows SDK 的 SHELLEXECUTEINFOW 布局一致
// （64 位，指针 8 字节对齐；cbSize/fMask/hwnd/lpVerb/lpFile/lpParameters/
// lpDirectory/nShow/hInstApp/lpIDList/lpClass/hKeyClass/dwHotKey/hIcon/hProcess）。
type shellExecuteInfo struct {
	CbSize       uint32
	FMask        uint32
	Hwnd         windows.Handle
	LpVerb       *uint16
	LpFile       *uint16
	LpParameters *uint16
	LpDirectory  *uint16
	NShow        int32
	HInstApp     windows.Handle
	LpIDList     uintptr
	LpClass      *uint16
	HKeyClass    windows.Handle
	DwHotKey     uint32
	HIcon        windows.Handle
	HProcess     windows.Handle
}

const (
	seeMaskIDList   = 0x00000004 // SEE_MASK_IDLIST
	coinitApartment = 0x2        // COINIT_APARTMENTTHREADED
)

var shellExecuteExW = windows.NewLazySystemDLL("shell32").NewProc("ShellExecuteExW")

// ole32 的 CoInitializeEx/CoUninitialize：launchPIDLRaw 需要拿 HRESULT 区分
// S_OK（本线程首次初始化，须配对 CoUninitialize）与 S_FALSE（本线程已初始化，
// 不重复释放）——x/sys 的包装把两者都归为成功，无法区分。
var (
	procCoInitializeEx = windows.NewLazySystemDLL("ole32").NewProc("CoInitializeEx")
	procCoUninitialize = windows.NewLazySystemDLL("ole32").NewProc("CoUninitialize")
)

// launchPIDL 把十六进制序列化的 ITEMIDLIST 还原为绝对 PIDL，
// 用 ShellExecuteEx + SEE_MASK_IDLIST 直接启动该 shell 命名空间项
// （控制面板、此电脑、回收站、现代应用等虚拟 / 非文件系统项都能正常打开）。
func launchPIDL(hexStr string) error {
	raw, err := hex.DecodeString(hexStr)
	if err != nil {
		return err
	}
	return launchPIDLRaw(raw)
}

// validPIDLSeq 校验 ITEMIDLIST 的 SHITEMID 链结构：每项 cb ≥ 2（至少容纳
// 自身长度字段）且累计不越界，出现 cb==0 即视为终止项（其后字节 shell32
// 会忽略）。用于把 CLaunch.ini 里的十六进制 PIDL 交给 ShellExecuteEx 之前
// 的结构校验——损坏/被篡改的字节不再直接传给 shell32（防越界读取类异常）。
// 空串也返回 true（调用方会补 2 字节终止项，与旧行为一致）。
func validPIDLSeq(raw []byte) bool {
	off := 0
	for off < len(raw) {
		if off+2 > len(raw) {
			return false
		}
		cb := int(raw[off]) | int(raw[off+1])<<8
		if cb == 0 {
			return true // 终止项（0x0000）
		}
		if cb < 2 || off+cb > len(raw) {
			return false
		}
		off += cb
	}
	return true // 无终止项但结构合法，调用方会补 0x0000
}

// launchPIDLRaw 用 ShellExecuteEx + SEE_MASK_IDLIST 启动一个绝对 PIDL（ITEMIDLIST 字节）。
func launchPIDLRaw(raw []byte) error {
	// 结构校验：损坏的 SHITEMID 链（cb < 2 / 越界）不交给 shell32。
	if !validPIDLSeq(raw) {
		return errors.New("PIDL 结构非法（SHITEMID 长度越界）")
	}
	// ITEMIDLIST 必须以 2 字节 0x0000 结尾；CLaunch 多半已带，保险起见补上。
	if len(raw) < 2 || raw[len(raw)-2] != 0 || raw[len(raw)-1] != 0 {
		raw = append(raw, 0, 0)
	}

	// 确保 COM 已初始化：S_OK = 本线程首次初始化，结束前须配对
	// CoUninitialize；S_FALSE = 本线程已初始化（重复调用幂等），不重复释放，
	// 避免破坏既有调用方的 COM 状态。
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartment)
	if int32(hr) == 0 {
		defer procCoUninitialize.Call()
	}

	sei := &shellExecuteInfo{
		CbSize:   uint32(unsafe.Sizeof(shellExecuteInfo{})),
		FMask:    seeMaskIDList,
		Hwnd:     windows.Handle(launchOwnerHwnd), // 错误弹窗所有者：置顶时也能盖在上面
		LpIDList: uintptr(unsafe.Pointer(&raw[0])), // raw 在本次调用期间一直存活，地址稳定
		NShow:    windows.SW_SHOWNORMAL,
	}
	r, _, e := shellExecuteExW.Call(uintptr(unsafe.Pointer(sei)))
	if r == 0 {
		return e
	}
	return nil
}

// launchAppID 用 explorer.exe shell:AppsFolder\<AppUserModelID> 启动 UWP / 现代应用。
func launchAppID(appID string) error {
	target := "shell:AppsFolder\\" + appID
	return shellLaunch("open", "explorer.exe", target, "")
}

// launchCSIDL 用 SHGetSpecialFolderLocation 取 CSIDL 特殊文件夹的 PIDL 后启动
// （桌面、文档等实体文件夹与此电脑、回收站、控制面板等虚拟项都能打开）。
func launchCSIDL(csidl int) error {
	var pidl *uint16
	r, _, _ := shGetSpecialFolderLocation.Call(0, uintptr(csidl), uintptr(unsafe.Pointer(&pidl)))
	if int32(r) < 0 || pidl == nil {
		return fmt.Errorf("SHGetSpecialFolderLocation 失败: hr=%#x", uint32(int32(r)))
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(pidl))
	return launchPIDLRaw(itemIDListBytes(pidl))
}

// shGetSpecialFolderLocation 声明：HRESULT SHGetSpecialFolderLocation(HWND, int CSIDL, PIDLIST_ABSOLUTE*)。
// 用经典导出名（无 A/W 后缀），比 SHGetFolderLocationW 兼容性更好。
var shGetSpecialFolderLocation = windows.NewLazySystemDLL("shell32").NewProc("SHGetSpecialFolderLocation")

// itemIDListBytes 按 SHITEMID{cb,abData} 结构遍历 PIDL（到 cb==0 的终止项），
// 把整条 ITEMIDLIST（含终止项）拷贝为 []byte。上限 64KB 防止异常数据死循环。
func itemIDListBytes(pidl *uint16) []byte {
	const maxSize = 1 << 16
	base := unsafe.Pointer(pidl)
	off := 0
	for off < maxSize {
		cb := int(*(*uint16)(unsafe.Add(base, off)))
		if cb == 0 {
			off += 2 // 终止项固定 2 字节 0x0000
			break
		}
		off += cb
	}
	out := make([]byte, off)
	copy(out, unsafe.Slice((*byte)(base), off))
	return out
}
