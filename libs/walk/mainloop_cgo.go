// Copyright 2019 The Walk Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// +build windows,walk_use_cgo

package walk

import (
	"unsafe"

	"claunch-search/libs/win"
)

// #include <windows.h>
//
// extern void shimRunSynchronized(uintptr_t fb);
// extern unsigned char shimHandleKeyDown(uintptr_t fb, uintptr_t m);
//
// static int mainloop(uintptr_t handle_ptr, uintptr_t fb_ptr)
// {
//     HANDLE *hwnd = (HANDLE *)handle_ptr;
//     MSG m;
//     int r;
//
//     while (*hwnd) {
//         r = GetMessage(&m, NULL, 0, 0);
//         if (!r)
//             return m.wParam;
//         else if (r < 0)
//             return -1;
//         if (m.message == WM_KEYDOWN) {
//             if (shimHandleKeyDown(fb_ptr, (uintptr_t)&m))
//                 continue;
//             // 单一 MainWindow、无对话框/默认按钮：回车/ESC 自行处理，跳过
//             // IsDialogMessage 以免因找不到默认按钮而播放系统“叮”报错声。
//             // 注意：不调用 TranslateMessage——回车字符(CR)会被 ShellExecuteEx
//             // 启动期间内部消息泵取走，泵里的对话框处理找不到默认按钮照样播
//             // “叮”（与 WM_CHAR 分支注释同理）。
//             if (m.wParam == VK_RETURN || m.wParam == VK_ESCAPE) {
//                 DispatchMessage(&m);
//                 shimRunSynchronized(fb_ptr);
//                 continue;
//             }
//         } else if (m.message == WM_KEYUP) {
//             // 回车/Tab/ESC 的抬起消息同样跳过 IsDialogMessage（主窗口无对话框
//             // 语义，理由见 WM_KEYDOWN 分支注释），直接分派给焦点控件。
//             if (m.wParam == VK_RETURN || m.wParam == VK_TAB || m.wParam == VK_ESCAPE) {
//                 TranslateMessage(&m);
//                 DispatchMessage(&m);
//                 shimRunSynchronized(fb_ptr);
//                 continue;
//             }
//         } else if (m.message == WM_SYSKEYDOWN) {
//             // 窗口内热键（Alt+1 等）由子类化窗口过程处理；IsDialogMessage 找不到
//             // 助记键控件会播放“叮”声，直接分派跳过（与 RETURN/ESC 同理）。
//             // 不调用 TranslateMessage：Alt 组合键启动程序时 ShellExecuteEx 的
//             // 内部消息泵会取走队列里的 WM_SYSCHAR，泵里找不到助记键照样播“叮”
//             // （与 WM_KEYDOWN 的 RETURN/ESC/TAB 同理）。
//             DispatchMessage(&m);
//             shimRunSynchronized(fb_ptr);
//             continue;
//         } else if (m.message == WM_SYSCHAR) {
//             // Alt+字母 的 WM_SYSCHAR 落进 DefWindowProc 会转成 SC_KEYMENU，
//             // 主窗口没有菜单栏就退回系统菜单找助记键，找不到播“叮”声，直接
//             // 丢弃；保留 VK_SPACE（Alt+Space 系统菜单靠它走 DefWindowProc）。
//             // 注意：对话框场景需要按窗口区分，勿在此无条件丢弃。
//             if (m.wParam != VK_SPACE) {
//                 shimRunSynchronized(fb_ptr);
//                 continue;
//             }
//         } else if (m.message == WM_CHAR) {
//             // Enter 的字符(CR)也会触发 IsDialogMessage 的“叮”，直接丢弃。
//             if (m.wParam == VK_RETURN) {
//                 shimRunSynchronized(fb_ptr);
//                 continue;
//             }
//         }
//         if (!IsDialogMessage(*hwnd, &m)) {
//             TranslateMessage(&m);
//             DispatchMessage(&m);
//         }
//         shimRunSynchronized(fb_ptr);
//     }
//     return 0;
// }
import "C"

//export shimHandleKeyDown
func shimHandleKeyDown(fb uintptr, msg uintptr) bool {
	return (*FormBase)(unsafe.Pointer(fb)).handleKeyDown((*win.MSG)(unsafe.Pointer(msg)))
}

//export shimRunSynchronized
func shimRunSynchronized(fb uintptr) {
	(*FormBase)(unsafe.Pointer(fb)).group.RunSynchronized()
}

func (fb *FormBase) mainLoop() int {
	return int(C.mainloop(C.uintptr_t(uintptr(unsafe.Pointer(&fb.hWnd))), C.uintptr_t(uintptr(unsafe.Pointer(fb)))))
}
