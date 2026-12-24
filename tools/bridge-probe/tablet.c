// A bounded Win32 check for tablet builds. Painting and user input have
// separate success markers. A mouse can also produce the four tap events.
#define UNICODE
#define _UNICODE
#include <windows.h>
#include <windowsx.h>
#include <stdio.h>
#include <string.h>

static RECT targets[4];
static BOOL interactive, painted;
static unsigned hits;

static BOOL paint(HWND window, HDC dc) {
    RECT area;
    if (!GetClientRect(window, &area)) return FALSE;
    int w = area.right, h = area.bottom;
    int size = min(w, h) / 5;
    if (size < 32) return FALSE;
    int gap = size / 4;
    FillRect(dc, &area, (HBRUSH)GetStockObject(WHITE_BRUSH));
    SetBkMode(dc, TRANSPARENT);
    SetTextColor(dc, RGB(24, 47, 78));
    DrawTextW(dc, interactive ? L"Tap each corner" : L"FelixBridge",
              -1, &area, DT_CENTER | DT_VCENTER | DT_SINGLELINE);
    for (unsigned i = 0; i < 4; ++i) {
        int x = (i & 1) ? w - gap - size : gap;
        int y = (i & 2) ? h - gap - size : gap;
        SetRect(&targets[i], x, y, x + size, y + size);
        COLORREF c = (hits & (1u << i)) ? RGB(21, 137, 95) : RGB(31, 93, 177);
        SetDCBrushColor(dc, c);
        if (!FillRect(dc, &targets[i], (HBRUSH)GetStockObject(DC_BRUSH)) ||
            GetPixel(dc, x + size/2, y + size/2) != c) return FALSE;
    }
    return TRUE;
}

static LRESULT CALLBACK events(HWND window, UINT message, WPARAM wp, LPARAM lp) {
    switch (message) {
    case WM_SIZE:
        painted = FALSE;
        InvalidateRect(window, NULL, FALSE);
        return 0;
    case WM_DPICHANGED: {
        const RECT *r = (const RECT *)lp;
        SetWindowPos(window, NULL, r->left, r->top, r->right - r->left,
                     r->bottom - r->top, SWP_NOZORDER | SWP_NOACTIVATE);
        return 0;
    }
    case WM_PAINT: {
        PAINTSTRUCT p;
        HDC dc = BeginPaint(window, &p);
        painted = dc && paint(window, dc);
        EndPaint(window, &p);
        if (interactive && painted && hits == 15) PostQuitMessage(0);
        return 0;
    }
    case WM_LBUTTONDOWN: {
        if (!interactive || !painted) return 0;
        POINT pt = { GET_X_LPARAM(lp), GET_Y_LPARAM(lp) };
        for (unsigned i = 0; i < 4; ++i)
            if (PtInRect(&targets[i], pt)) hits |= 1u << i;
        InvalidateRect(window, NULL, FALSE);
        return 0;
    }
    case WM_TIMER:
        PostQuitMessage(!interactive && painted && IsWindowVisible(window) ? 0 : 4);
        return 0;
    case WM_DESTROY:
        PostQuitMessage(5); // early close
        return 0;
    }
    return DefWindowProcW(window, message, wp, lp);
}

int main(int argc, char **argv) {
    interactive = argc == 2 && !strcmp(argv[1], "--tap");
    if (!interactive && (argc != 2 || strcmp(argv[1], "--paint"))) return 1;
    SetProcessDPIAware();
    WNDCLASSW wc = {.lpfnWndProc = events, .hInstance = GetModuleHandleW(NULL),
                    .lpszClassName = L"FelixBridgeTabletProbe", .hCursor = LoadCursorW(NULL, IDC_ARROW)};
    if (!RegisterClassW(&wc)) return 2;
    HWND window = CreateWindowW(wc.lpszClassName, L"FelixBridge Tablet", WS_OVERLAPPEDWINDOW,
                                CW_USEDEFAULT, CW_USEDEFAULT, 640, 480, NULL, NULL, wc.hInstance, NULL);
    if (!window) return 3;
    ShowWindow(window, SW_SHOWMAXIMIZED);
    UpdateWindow(window);
    if (!SetTimer(window, 1, interactive ? 60000 : 1500, NULL)) return 4;
    MSG msg;
    int result;
    while ((result = GetMessageW(&msg, NULL, 0, 0)) > 0) {
        TranslateMessage(&msg);
        DispatchMessageW(&msg);
    }
    if (result < 0 || msg.wParam != 0 || !painted || (interactive && hits != 15)) return 5;
    puts(interactive ? "FELIX-BRIDGE-TABLET-TAP" : "FELIX-BRIDGE-TABLET-PAINT");
    return 0;
}
