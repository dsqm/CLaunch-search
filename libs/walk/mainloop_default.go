// Copyright 2019 The Walk Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// +build windows,!walk_use_cgo

package walk

import (
	"unsafe"

	"claunch-search/libs/win"
)

func (fb *FormBase) mainLoop() int {
	msg := (*win.MSG)(unsafe.Pointer(win.GlobalAlloc(0, unsafe.Sizeof(win.MSG{}))))
	defer win.GlobalFree(win.HGLOBAL(unsafe.Pointer(msg)))

	for fb.hWnd != 0 {
		switch win.GetMessage(msg, 0, 0, 0) {
		case 0:
			return int(msg.WParam)

		case -1:
			return -1
		}

		switch msg.Message {
		case win.WM_KEYDOWN:
			if fb.handleKeyDown(msg) {
				continue
			}
			// 仅主窗口跳过 IsDialogMessage（避免找不到默认按钮/焦点无法导航时
			// 播放系统“叮”报错声）：回车由搜索框 KeyDown 处理、ESC 由搜索框/列表/
			// 主窗口子类化统一处理（见 main.go 的 escKeyFunc）、Tab 由搜索框子类化
			// 拦截做搜索结果上下切换，直接分派给焦点控件即可。
			// 对话框（如设置窗口）保持标准行为：RETURN/ESC/TAB 交给 IsDialogMessage
			// 激活确定/取消按钮、焦点导航。
			if _, isDlg := fb.window.(*Dialog); !isDlg {
				if msg.WParam == win.VK_ESCAPE {
					// ESC 统一转交主窗口（mwWndProc 拦截，见 main.go escKeyFunc）：
					// 焦点可能落在任意子控件上（列表/状态栏等），直接发给焦点控件
					// 会漏掉 walk 内部控件；转交主窗口后任何焦点都生效。
					// 不调用 TranslateMessage，因此不会生成 WM_CHAR，也不会有
					// IsDialogMessage 的系统“叮”声。
					win.SendMessage(fb.hWnd, msg.Message, msg.WParam, msg.LParam)
					fb.group.RunSynchronized()
					continue
				}
				if msg.WParam == win.VK_RETURN || msg.WParam == win.VK_TAB {
					// 不调用 TranslateMessage：回车/Tab 的字符消息（CR/0x09）对主窗口
					// 无用（回车由 KeyDown 启动、Tab 由搜索框子类化拦截）。若生成，
					// 启动期间 ShellExecuteEx 的内部消息泵会把它取走——泵里的对话框
					// 处理把 CR 当作默认按钮激活，找不到默认按钮就播系统“叮”声
					// （“回车启动程序出现叮咚声”的根源；与上方 ESC 分支同理）。
					win.DispatchMessage(msg)
					fb.group.RunSynchronized()
					continue
				}
			}
		case win.WM_KEYUP:
			// 主窗口：回车/Tab/ESC 的抬起消息同样跳过 IsDialogMessage，直接分派
			// 给焦点控件。按键释放本身不播“叮”，但 IsDialogMessage 对这三键有
			// 焦点导航/默认按钮处理语义（见上方 WM_KEYDOWN 注释），主窗口没有
			// 对话框语义，一律不交给它；对话框保持标准行为。
			if _, isDlg := fb.window.(*Dialog); !isDlg {
				if msg.WParam == win.VK_RETURN || msg.WParam == win.VK_TAB || msg.WParam == win.VK_ESCAPE {
					win.TranslateMessage(msg)
					win.DispatchMessage(msg)
					fb.group.RunSynchronized()
					continue
				}
			}
		case win.WM_SYSKEYUP:
			// 主窗口：Alt+回车/Tab/ESC 的抬起消息同样跳过 IsDialogMessage
			// （与上方 WM_KEYUP 同理，补齐 WM_SYSKEYDOWN/WM_SYSCHAR 之外的
			// 最后一个系统键消息缺口；对话框保持标准行为）。
			if _, isDlg := fb.window.(*Dialog); !isDlg {
				if msg.WParam == win.VK_RETURN || msg.WParam == win.VK_TAB || msg.WParam == win.VK_ESCAPE {
					win.TranslateMessage(msg)
					win.DispatchMessage(msg)
					fb.group.RunSynchronized()
					continue
				}
			}
		case win.WM_SYSKEYDOWN:
			// 窗口内热键（Alt+1 等，见 hotkey.go）由主窗口/搜索框/列表的子类化
			// 窗口过程在按键消息里匹配执行。IsDialogMessage 会把 Alt+字母 当作
			// 控件助记键查找：主窗口没有带 & 的助记键控件，找不到就播放系统
			// “叮”报错声（消息仍会分派，于是热键执行了还带一声叮）。与上方
			// RETURN/ESC/TAB 同理，仅主窗口直接分派、跳过 IsDialogMessage；
			// 对话框（如设置窗口）保持标准助记键行为——例外：对话框正在进行
			// 快捷键录入（SuppressDialogSysKey，见 dialog.go / hotkey.go）时
			// 同样跳过，否则设置页按 Alt 组合键录入快捷键会因找不到助记键而
			// 叮咚响。
			// 注意不调用 TranslateMessage：它会生成 WM_SYSCHAR，Alt 组合键
			// 启动程序时（hotkeyDispatch 走 ShellExecuteEx）其内部消息泵会把
			// 队列里的 WM_SYSCHAR 取走——泵里没有菜单/助记键，找不到照样播
			// “叮”（与上方 WM_KEYDOWN 的 RETURN/ESC/TAB 不 TranslateMessage
			// 同理，这是 Alt 热键叮咚的又一根源）。主窗口/录制中的对话框都
			// 不需要 Alt 字符，直接分派即可；Alt+Space 系统菜单、Alt+F4 关闭
			// 由 WM_SYSKEYDOWN 的 DefWindowProc 处理，不依赖 WM_SYSCHAR。
			if _, isDlg := fb.window.(*Dialog); !isDlg || SuppressDialogSysKey {
				win.DispatchMessage(msg)
				fb.group.RunSynchronized()
				continue
			}
		case win.WM_SYSCHAR:
			// Alt+字母 经 TranslateMessage 生成 WM_SYSCHAR。这条消息不能落进
			// DefWindowProc：它会把助记键查不到时转成 SC_KEYMENU 送进菜单系统，
			// 主窗口没有菜单栏就退回系统菜单里找助记键，找不到照样播“叮”声
			// （Alt+1 等热键执行时的那声叮就是这条链路来的）。主窗口没有菜单/
			// 助记键，直接丢弃（与上方 WM_CHAR 的 CR/TAB/ESC 同理）；唯一例外
			// 是 VK_SPACE——Alt+Space 的系统菜单要靠这条 WM_SYSCHAR 走
			// DefWindowProc，保留原样。对话框（如设置窗口）保持标准助记键
			// 行为——例外：对话框正在进行快捷键录入（SuppressDialogSysKey）
			// 时同样丢弃非空格系统字符（理由同上）。
			if _, isDlg := fb.window.(*Dialog); !isDlg || SuppressDialogSysKey {
				if msg.WParam != win.VK_SPACE {
					fb.group.RunSynchronized()
					continue
				}
			}
		case win.WM_CHAR:
			// Enter 经 TranslateMessage 会生成 CR(0x0D) 字符消息、Tab 生成 0x09、
			// ESC 生成 0x1B；IsDialogMessage 仍会把它当作“默认按钮激活”而播放
			// 系统“叮”报错声。直接丢弃这些字符（Tab 已由 LineEdit 子类化处理）。
			if msg.WParam == win.VK_RETURN || msg.WParam == win.VK_TAB || msg.WParam == win.VK_ESCAPE {
				// 主窗口：Enter/Tab/ESC 的字符消息直接丢弃（Tab 已由 LineEdit
				// 子类化处理，ESC 由主窗口统一拦截，Enter 不需要文本插入）。
				// 对话框例外：多行编辑框（如设置页的屏蔽路径输入框）需要
				// Enter 的 CR 字符消息来换行——ES_WANTRETURN 在 WM_CHAR 层
				// 生效，这里丢弃就永远换不了行。对话框只丢 TAB/ESC
				// （IsDialogMessage 已处理焦点导航与取消）。
				if _, isDlg := fb.window.(*Dialog); isDlg {
					if msg.WParam == win.VK_TAB || msg.WParam == win.VK_ESCAPE {
						fb.group.RunSynchronized()
						continue
					}
				} else {
					fb.group.RunSynchronized()
					continue
				}
			}
		}

		if !win.IsDialogMessage(fb.hWnd, msg) {
			win.TranslateMessage(msg)
			win.DispatchMessage(msg)
		}

		fb.group.RunSynchronized()
	}

	return 0
}
