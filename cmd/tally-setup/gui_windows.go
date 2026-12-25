//go:build windows

package main

import (
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A small native Win32 wizard window: no runtime, no framework, nothing to install. The worker goroutine sets a
// view (what the page shows) and waits for a button; the window thread only draws views and reports clicks.

type view struct {
	Title, Body       string
	CodeLabel         string // shown with a text field when not empty
	Code              string
	ServerLabel       string // shown with a text field when not empty
	Server            string
	Big               string // large confirmation code
	Status            string // small line under everything
	Progress          bool   // moving progress bar
	Primary, Second   string // button captions; "" hides the button
	CanClose, Danger  bool
	FocusCode, NoBack bool
}

type event struct {
	button       int // 1 primary, 2 secondary, 0 window closed
	code, server string
}

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	comctl32 = windows.NewLazySystemDLL("comctl32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	pRegisterClassEx  = user32.NewProc("RegisterClassExW")
	pCreateWindowEx   = user32.NewProc("CreateWindowExW")
	pDefWindowProc    = user32.NewProc("DefWindowProcW")
	pGetMessage       = user32.NewProc("GetMessageW")
	pTranslateMessage = user32.NewProc("TranslateMessage")
	pDispatchMessage  = user32.NewProc("DispatchMessageW")
	pIsDialogMessage  = user32.NewProc("IsDialogMessageW")
	pPostMessage      = user32.NewProc("PostMessageW")
	pSendMessage      = user32.NewProc("SendMessageW")
	pShowWindow       = user32.NewProc("ShowWindow")
	pSetWindowText    = user32.NewProc("SetWindowTextW")
	pGetWindowText    = user32.NewProc("GetWindowTextW")
	pGetWindowTextLen = user32.NewProc("GetWindowTextLengthW")
	pEnableWindow     = user32.NewProc("EnableWindow")
	pDestroyWindow    = user32.NewProc("DestroyWindow")
	pPostQuitMessage  = user32.NewProc("PostQuitMessage")
	pLoadCursor       = user32.NewProc("LoadCursorW")
	pLoadIcon         = user32.NewProc("LoadIconW")
	pMessageBox       = user32.NewProc("MessageBoxW")
	pGetDpiForSystem  = user32.NewProc("GetDpiForSystem")
	pBeginPaint       = user32.NewProc("BeginPaint")
	pEndPaint         = user32.NewProc("EndPaint")
	pFillRect         = user32.NewProc("FillRect")
	pDrawText         = user32.NewProc("DrawTextW")
	pSetFocus         = user32.NewProc("SetFocus")
	pGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	pSetForeground    = user32.NewProc("SetForegroundWindow")
	pInvalidateRect   = user32.NewProc("InvalidateRect")
	pCreateFont       = gdi32.NewProc("CreateFontW")
	pCreateSolidBrush = gdi32.NewProc("CreateSolidBrush")
	pSelectObject     = gdi32.NewProc("SelectObject")
	pSetBkMode        = gdi32.NewProc("SetBkMode")
	pSetTextColor     = gdi32.NewProc("SetTextColor")
	pInitCommonCtrls  = comctl32.NewProc("InitCommonControlsEx")
	pGetModuleHandle  = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmDestroy, wmClose, wmCommand, wmPaint, wmCtlColorStatic, wmCtlColorBtn, wmSetFont, wmApp = 0x2, 0x10, 0x111, 0xF, 0x138, 0x135, 0x30, 0x8000
	wsOverlappedSys                                                                           = 0x00C00000 | 0x00080000 | 0x00020000 // caption, system menu, minimize
	wsChild, wsVisible, wsTabStop, wsBorder                                                   = 0x40000000, 0x10000000, 0x00010000, 0x00800000
	esAutoHScroll, esUppercase, bsDefPush, ssCenter                                           = 0x80, 0x8, 0x1, 0x1
	wsExClientEdge, pbsMarquee, pbmSetMarquee                                                 = 0x200, 0x08, 0x400 + 10
	swHide, swShow                                                                            = 0, 5
	idPrimary, idSecond                                                                       = 101, 102
	brand, ink, muted, white, danger                                                          = 0x8A5A1F, 0x2A2A2A, 0x6B6B6B, 0xFFFFFF, 0x2D2DC0 // BGR
)

type rect struct{ L, T, R, B int32 }
type msg struct {
	Hwnd           uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	X, Y           int32
	Private        uint32
}
type paintStruct struct {
	Hdc                uintptr
	Erase              int32
	Rc                 rect
	Restore, IncUpdate int32
	Reserved           [32]byte
}
type wndClassEx struct {
	Size, Style                        uint32
	WndProc                            uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	IconSm                             uintptr
}

type window struct {
	hwnd                                                               uintptr
	title, body, codeLbl, code, srvLbl, srv, big, status, prog, b1, b2 uintptr
	fTitle, fBody, fBig, fSmall, fSide                                 uintptr
	white, side                                                        uintptr
	dpi                                                                int32

	mu      sync.Mutex
	v       view
	events  chan event
	product string
}

var win *window

func s(v int32) int32 { return v * win.dpi / 96 }

func utf16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

// runWindow creates the window on this (locked) thread, starts work in a goroutine and pumps messages until closed.
func runWindow(product string, work func(w *window)) {
	runtime.LockOSThread()
	w := &window{events: make(chan event, 1), product: product}
	win = w
	icc := [2]uint32{8, 0x00000020 | 0x000000FF} // ICC_PROGRESS_CLASS and standard classes
	pInitCommonCtrls.Call(uintptr(unsafe.Pointer(&icc)))
	w.dpi = 96
	if pGetDpiForSystem.Find() == nil {
		if d, _, _ := pGetDpiForSystem.Call(); d > 0 {
			w.dpi = int32(d)
		}
	}
	inst, _, _ := pGetModuleHandle.Call(0)
	cursor, _, _ := pLoadCursor.Call(0, 32512)
	icon, _, _ := pLoadIcon.Call(inst, 1) // the setup's own icon (resource 1, from go-winres); 0 → default
	w.white, _, _ = pCreateSolidBrush.Call(white)
	w.side, _, _ = pCreateSolidBrush.Call(brand)
	cls := wndClassEx{WndProc: syscall.NewCallback(wndProc), Instance: inst, Icon: icon, IconSm: icon, Cursor: cursor, Background: w.white, ClassName: utf16("ExcelTallyConnectorSetup")}
	cls.Size = uint32(unsafe.Sizeof(cls))
	pRegisterClassEx.Call(uintptr(unsafe.Pointer(&cls)))

	font := func(pt int32, weight int32) uintptr {
		h, _, _ := pCreateFont.Call(uintptr(-(pt * w.dpi / 72)), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(utf16("Segoe UI"))))
		return h
	}
	w.fTitle, w.fBody, w.fBig, w.fSmall, w.fSide = font(15, 600), font(10, 400), font(26, 700), font(9, 400), font(12, 600)

	W, H := s(680), s(440)
	sx, _, _ := pGetSystemMetrics.Call(0)
	sy, _, _ := pGetSystemMetrics.Call(1)
	w.hwnd, _, _ = pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(cls.ClassName)), uintptr(unsafe.Pointer(utf16(product+" Setup"))), wsOverlappedSys,
		uintptr((int32(sx)-W)/2), uintptr((int32(sy)-H)/2), uintptr(W), uintptr(H), 0, 0, inst, 0)

	left, width := s(200), s(440)
	ctl := func(class string, style, ex uintptr, x, y, cw, ch int32, f uintptr, id uintptr) uintptr {
		h, _, _ := pCreateWindowEx.Call(ex, uintptr(unsafe.Pointer(utf16(class))), 0, wsChild|style, uintptr(x), uintptr(y), uintptr(cw), uintptr(ch), w.hwnd, id, inst, 0)
		pSendMessage.Call(h, wmSetFont, f, 1)
		return h
	}
	w.title = ctl("STATIC", wsVisible, 0, left, s(24), width, s(32), w.fTitle, 0)
	w.body = ctl("STATIC", wsVisible, 0, left, s(64), width, s(120), w.fBody, 0)
	w.codeLbl = ctl("STATIC", 0, 0, left, s(190), width, s(20), w.fBody, 0)
	w.code = ctl("EDIT", wsTabStop|wsBorder|esAutoHScroll|esUppercase, 0, left, s(212), s(200), s(28), w.fSide, 0)
	w.srvLbl = ctl("STATIC", 0, 0, left, s(248), width, s(20), w.fBody, 0)
	w.srv = ctl("EDIT", wsTabStop|wsBorder|esAutoHScroll, 0, left, s(270), width, s(26), w.fBody, 0)
	w.big = ctl("STATIC", ssCenter, 0, left, s(190), width, s(52), w.fBig, 0)
	w.prog = ctl("msctls_progress32", pbsMarquee, 0, left, s(304), width, s(10), 0, 0)
	w.status = ctl("STATIC", wsVisible, 0, left, s(320), width, s(36), w.fSmall, 0)
	w.b2 = ctl("BUTTON", wsTabStop, 0, left+width-s(250), s(362), s(120), s(32), w.fBody, idSecond)
	w.b1 = ctl("BUTTON", wsTabStop|bsDefPush, 0, left+width-s(120), s(362), s(120), s(32), w.fBody, idPrimary)
	pSendMessage.Call(w.prog, pbmSetMarquee, 1, 30)

	pShowWindow.Call(w.hwnd, swShow)
	pSetForeground.Call(w.hwnd)
	go func() {
		work(w)
		pPostMessage.Call(w.hwnd, wmClose+0x7000, 0, 0) // closes the window when the work is done
	}()
	var m msg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if d, _, _ := pIsDialogMessage.Call(w.hwnd, uintptr(unsafe.Pointer(&m))); d != 0 {
			continue
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// show sets the page and returns at once.
func (w *window) show(v view) {
	w.mu.Lock()
	w.v = v
	w.mu.Unlock()
	pPostMessage.Call(w.hwnd, wmApp, 0, 0)
}

// ask sets the page and waits for a button (or the window being closed: button 0).
func (w *window) ask(v view) event {
	for len(w.events) > 0 {
		<-w.events
	}
	v.CanClose = true
	w.show(v)
	return <-w.events
}

func (w *window) render() {
	w.mu.Lock()
	v := w.v
	w.mu.Unlock()
	set := func(h uintptr, text string) { pSetWindowText.Call(h, uintptr(unsafe.Pointer(utf16(text)))) }
	vis := func(h uintptr, on bool) {
		if on {
			pShowWindow.Call(h, swShow)
		} else {
			pShowWindow.Call(h, swHide)
		}
	}
	set(w.title, v.Title)
	set(w.body, v.Body)
	set(w.codeLbl, v.CodeLabel)
	vis(w.codeLbl, v.CodeLabel != "")
	vis(w.code, v.CodeLabel != "")
	if v.CodeLabel != "" && text(w.code) == "" {
		set(w.code, v.Code)
	}
	set(w.srvLbl, v.ServerLabel)
	vis(w.srvLbl, v.ServerLabel != "")
	vis(w.srv, v.ServerLabel != "")
	if v.ServerLabel != "" && text(w.srv) == "" {
		set(w.srv, v.Server)
	}
	set(w.big, v.Big)
	vis(w.big, v.Big != "")
	vis(w.prog, v.Progress)
	set(w.status, v.Status)
	set(w.b1, v.Primary)
	vis(w.b1, v.Primary != "")
	set(w.b2, v.Second)
	vis(w.b2, v.Second != "")
	pEnableWindow.Call(w.b1, boolArg(v.CanClose))
	pEnableWindow.Call(w.b2, boolArg(v.CanClose))
	if v.FocusCode && v.CodeLabel != "" {
		pSetFocus.Call(w.code)
	} else if v.Primary != "" {
		pSetFocus.Call(w.b1)
	}
	pInvalidateRect.Call(w.hwnd, 0, 1)
}

func boolArg(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

func text(h uintptr) string {
	n, _, _ := pGetWindowTextLen.Call(h)
	buf := make([]uint16, n+1)
	pGetWindowText.Call(h, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return windows.UTF16ToString(buf)
}

func (w *window) send(button int) {
	e := event{button: button, code: text(w.code), server: text(w.srv)}
	select {
	case w.events <- e:
	default:
	}
}

func wndProc(hwnd, m, wp, lp uintptr) uintptr {
	w := win
	switch m {
	case wmApp:
		w.render()
		return 0
	case wmCommand:
		switch wp & 0xFFFF {
		case idPrimary, 1: // 1 = IDOK: Enter
			w.send(1)
		case idSecond:
			w.send(2)
		case 2: // IDCANCEL: Esc behaves like closing the window
			pPostMessage.Call(hwnd, wmClose, 0, 0)
		}
		return 0
	case wmClose:
		w.mu.Lock()
		closable := w.v.CanClose
		w.mu.Unlock()
		if closable { // never while installing: the work in progress must finish
			w.send(0)
		}
		return 0
	case wmClose + 0x7000:
		pDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	case wmCtlColorStatic:
		pSetBkMode.Call(wp, 1) // transparent
		color := uintptr(ink)
		w.mu.Lock()
		v := w.v
		w.mu.Unlock()
		switch lp {
		case w.big:
			color = brand
		case w.status:
			color = muted
			if v.Danger {
				color = danger
			}
		}
		pSetTextColor.Call(wp, color)
		return w.white
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		side := rect{0, 0, s(176), s(1000)}
		pFillRect.Call(hdc, uintptr(unsafe.Pointer(&side)), w.side)
		pSetBkMode.Call(hdc, 1)
		pSetTextColor.Call(hdc, white)
		old, _, _ := pSelectObject.Call(hdc, w.fSide)
		tr := rect{s(20), s(28), s(160), s(200)}
		pDrawText.Call(hdc, uintptr(unsafe.Pointer(utf16(w.product))), ^uintptr(0), uintptr(unsafe.Pointer(&tr)), 0x10) // DT_WORDBREAK
		pSelectObject.Call(hdc, w.fSmall)
		br := rect{s(20), s(110), s(160), s(400)}
		pDrawText.Call(hdc, uintptr(unsafe.Pointer(utf16("Connects TallyPrime on this PC to the Excel importer website.\n\nOutbound, encrypted connection only. TallyPrime is never opened to the internet."))), ^uintptr(0), uintptr(unsafe.Pointer(&br)), 0x10)
		pSelectObject.Call(hdc, old)
		pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, m, wp, lp)
	return r
}

// messageBox shows a native message box (icon: 0x40 information, 0x30 warning, 0x10 error; 0x24 = question yes/no).
func messageBox(title, text string, flags uintptr) int {
	r, _, _ := pMessageBox.Call(0, uintptr(unsafe.Pointer(utf16(text))), uintptr(unsafe.Pointer(utf16(title))), flags|0x00010000) // MB_SETFOREGROUND
	return int(r)
}
