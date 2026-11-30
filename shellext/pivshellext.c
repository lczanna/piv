// Piv Explorer command for the Windows 11 modern context menu.
//
// Implements a minimal in-process COM server exposing one IExplorerCommand:
// "Analyze in Excel with Piv". The verb is registered through the sparse
// package manifest in cmd/piv/embedded/AppxManifest.xml; the CLSID below must
// match the Clsid attributes there. Invoke launches `piv.exe open "<file>"`
// from the same directory as this DLL, so the DLL has no configuration and no
// registry dependencies of its own.
//
// Built by tools/build_windows_release.ps1 with LLVM-MinGW:
//   clang -shared -O2 -o PivShellExt.dll pivshellext.c pivshellext.def
//         -lole32 -lshlwapi -lshell32 -luuid

#define UNICODE
#define _UNICODE
#define COBJMACROS
#define CINTERFACE

#include <windows.h>
#include <shlwapi.h>
#include <shobjidl.h>
#include <strsafe.h>

// {7A4D7E96-2A19-4B6A-9C4F-7D7E14E5C201} - CLSID_PivAnalyzeCommand
static const GUID CLSID_PivAnalyzeCommand = {
    0x7a4d7e96, 0x2a19, 0x4b6a, {0x9c, 0x4f, 0x7d, 0x7e, 0x14, 0xe5, 0xc2, 0x01}};

static const GUID PIV_IID_IUnknown = {
    0x00000000, 0x0000, 0x0000, {0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}};
static const GUID PIV_IID_IClassFactory = {
    0x00000001, 0x0000, 0x0000, {0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}};
static const GUID PIV_IID_IExplorerCommand = {
    0xa08ce4d0, 0xfa25, 0x44ab, {0xb5, 0x7c, 0xc7, 0xb1, 0xc3, 0x23, 0xe0, 0xb9}};

static HMODULE g_module = NULL;
static volatile LONG g_objectCount = 0;

static void moduleSiblingPath(const wchar_t *fileName, wchar_t *out, size_t outChars) {
    wchar_t modulePath[MAX_PATH];
    DWORD len = GetModuleFileNameW(g_module, modulePath, MAX_PATH);
    out[0] = L'\0';
    if (len == 0 || len >= MAX_PATH) {
        return;
    }
    wchar_t *slash = wcsrchr(modulePath, L'\\');
    if (slash == NULL) {
        return;
    }
    *(slash + 1) = L'\0';
    StringCchCopyW(out, outChars, modulePath);
    StringCchCatW(out, outChars, fileName);
}

// ---------------------------------------------------------------------------
// IExplorerCommand implementation
// ---------------------------------------------------------------------------

typedef struct PivCommand {
    const IExplorerCommandVtbl *lpVtbl;
    LONG refCount;
} PivCommand;

static HRESULT STDMETHODCALLTYPE PivCommand_QueryInterface(IExplorerCommand *self, REFIID riid, void **ppv) {
    if (ppv == NULL) {
        return E_POINTER;
    }
    if (IsEqualIID(riid, &PIV_IID_IUnknown) || IsEqualIID(riid, &PIV_IID_IExplorerCommand)) {
        *ppv = self;
        IExplorerCommand_AddRef(self);
        return S_OK;
    }
    *ppv = NULL;
    return E_NOINTERFACE;
}

static ULONG STDMETHODCALLTYPE PivCommand_AddRef(IExplorerCommand *self) {
    PivCommand *command = (PivCommand *)self;
    return (ULONG)InterlockedIncrement(&command->refCount);
}

static ULONG STDMETHODCALLTYPE PivCommand_Release(IExplorerCommand *self) {
    PivCommand *command = (PivCommand *)self;
    LONG remaining = InterlockedDecrement(&command->refCount);
    if (remaining == 0) {
        HeapFree(GetProcessHeap(), 0, command);
        InterlockedDecrement(&g_objectCount);
    }
    return (ULONG)remaining;
}

static HRESULT STDMETHODCALLTYPE PivCommand_GetTitle(IExplorerCommand *self, IShellItemArray *items, LPWSTR *ppszName) {
    (void)self;
    (void)items;
    return SHStrDupW(L"Analyze in Excel with Piv", ppszName);
}

static HRESULT STDMETHODCALLTYPE PivCommand_GetIcon(IExplorerCommand *self, IShellItemArray *items, LPWSTR *ppszIcon) {
    (void)self;
    (void)items;
    wchar_t iconPath[MAX_PATH];
    moduleSiblingPath(L"piv.ico", iconPath, MAX_PATH);
    if (iconPath[0] == L'\0') {
        *ppszIcon = NULL;
        return E_FAIL;
    }
    return SHStrDupW(iconPath, ppszIcon);
}

static HRESULT STDMETHODCALLTYPE PivCommand_GetToolTip(IExplorerCommand *self, IShellItemArray *items, LPWSTR *ppszInfotip) {
    (void)self;
    (void)items;
    *ppszInfotip = NULL;
    return E_NOTIMPL;
}

static HRESULT STDMETHODCALLTYPE PivCommand_GetCanonicalName(IExplorerCommand *self, GUID *pguidCommandName) {
    (void)self;
    *pguidCommandName = CLSID_PivAnalyzeCommand;
    return S_OK;
}

static HRESULT STDMETHODCALLTYPE PivCommand_GetState(IExplorerCommand *self, IShellItemArray *items, BOOL okToBeSlow, EXPCMDSTATE *pCmdState) {
    (void)self;
    (void)items;
    (void)okToBeSlow;
    *pCmdState = ECS_ENABLED;
    return S_OK;
}

static HRESULT STDMETHODCALLTYPE PivCommand_Invoke(IExplorerCommand *self, IShellItemArray *items, IBindCtx *bindCtx) {
    (void)self;
    (void)bindCtx;
    if (items == NULL) {
        return S_OK;
    }
    IShellItem *item = NULL;
    if (FAILED(IShellItemArray_GetItemAt(items, 0, &item)) || item == NULL) {
        return S_OK;
    }
    LPWSTR filePath = NULL;
    HRESULT hr = IShellItem_GetDisplayName(item, SIGDN_FILESYSPATH, &filePath);
    IShellItem_Release(item);
    if (FAILED(hr) || filePath == NULL) {
        return S_OK;
    }

    wchar_t exePath[MAX_PATH];
    moduleSiblingPath(L"piv.exe", exePath, MAX_PATH);
    if (exePath[0] != L'\0') {
        wchar_t commandLine[2 * MAX_PATH + 32];
        if (SUCCEEDED(StringCchPrintfW(commandLine, ARRAYSIZE(commandLine), L"\"%s\" open \"%s\"", exePath, filePath))) {
            STARTUPINFOW si;
            PROCESS_INFORMATION pi;
            ZeroMemory(&si, sizeof(si));
            si.cb = sizeof(si);
            ZeroMemory(&pi, sizeof(pi));
            if (CreateProcessW(NULL, commandLine, NULL, NULL, FALSE, CREATE_NO_WINDOW, NULL, NULL, &si, &pi)) {
                CloseHandle(pi.hThread);
                CloseHandle(pi.hProcess);
            }
        }
    }
    CoTaskMemFree(filePath);
    return S_OK;
}

static HRESULT STDMETHODCALLTYPE PivCommand_GetFlags(IExplorerCommand *self, EXPCMDFLAGS *pFlags) {
    (void)self;
    *pFlags = ECF_DEFAULT;
    return S_OK;
}

static HRESULT STDMETHODCALLTYPE PivCommand_EnumSubCommands(IExplorerCommand *self, IEnumExplorerCommand **ppEnum) {
    (void)self;
    *ppEnum = NULL;
    return E_NOTIMPL;
}

static const IExplorerCommandVtbl pivCommandVtbl = {
    PivCommand_QueryInterface,
    PivCommand_AddRef,
    PivCommand_Release,
    PivCommand_GetTitle,
    PivCommand_GetIcon,
    PivCommand_GetToolTip,
    PivCommand_GetCanonicalName,
    PivCommand_GetState,
    PivCommand_Invoke,
    PivCommand_GetFlags,
    PivCommand_EnumSubCommands,
};

static HRESULT createPivCommand(REFIID riid, void **ppv) {
    PivCommand *command = (PivCommand *)HeapAlloc(GetProcessHeap(), 0, sizeof(PivCommand));
    if (command == NULL) {
        return E_OUTOFMEMORY;
    }
    command->lpVtbl = &pivCommandVtbl;
    command->refCount = 1;
    InterlockedIncrement(&g_objectCount);
    HRESULT hr = PivCommand_QueryInterface((IExplorerCommand *)command, riid, ppv);
    IExplorerCommand_Release((IExplorerCommand *)command);
    return hr;
}

// ---------------------------------------------------------------------------
// IClassFactory implementation
// ---------------------------------------------------------------------------

typedef struct PivClassFactory {
    const IClassFactoryVtbl *lpVtbl;
} PivClassFactory;

static HRESULT STDMETHODCALLTYPE PivFactory_QueryInterface(IClassFactory *self, REFIID riid, void **ppv) {
    if (ppv == NULL) {
        return E_POINTER;
    }
    if (IsEqualIID(riid, &PIV_IID_IUnknown) || IsEqualIID(riid, &PIV_IID_IClassFactory)) {
        *ppv = self;
        return S_OK;
    }
    *ppv = NULL;
    return E_NOINTERFACE;
}

static ULONG STDMETHODCALLTYPE PivFactory_AddRef(IClassFactory *self) {
    (void)self;
    return 2;
}

static ULONG STDMETHODCALLTYPE PivFactory_Release(IClassFactory *self) {
    (void)self;
    return 1;
}

static HRESULT STDMETHODCALLTYPE PivFactory_CreateInstance(IClassFactory *self, IUnknown *outer, REFIID riid, void **ppv) {
    (void)self;
    if (ppv == NULL) {
        return E_POINTER;
    }
    *ppv = NULL;
    if (outer != NULL) {
        return CLASS_E_NOAGGREGATION;
    }
    return createPivCommand(riid, ppv);
}

static HRESULT STDMETHODCALLTYPE PivFactory_LockServer(IClassFactory *self, BOOL lock) {
    (void)self;
    if (lock) {
        InterlockedIncrement(&g_objectCount);
    } else {
        InterlockedDecrement(&g_objectCount);
    }
    return S_OK;
}

static const IClassFactoryVtbl pivFactoryVtbl = {
    PivFactory_QueryInterface,
    PivFactory_AddRef,
    PivFactory_Release,
    PivFactory_CreateInstance,
    PivFactory_LockServer,
};

static PivClassFactory g_factory = {&pivFactoryVtbl};

// ---------------------------------------------------------------------------
// DLL entry points
// ---------------------------------------------------------------------------

BOOL WINAPI DllMain(HINSTANCE instance, DWORD reason, LPVOID reserved) {
    (void)reserved;
    if (reason == DLL_PROCESS_ATTACH) {
        g_module = (HMODULE)instance;
        DisableThreadLibraryCalls(instance);
    }
    return TRUE;
}

HRESULT WINAPI DllGetClassObject(REFCLSID rclsid, REFIID riid, void **ppv) {
    if (ppv == NULL) {
        return E_POINTER;
    }
    *ppv = NULL;
    if (!IsEqualCLSID(rclsid, &CLSID_PivAnalyzeCommand)) {
        return CLASS_E_CLASSNOTAVAILABLE;
    }
    return PivFactory_QueryInterface((IClassFactory *)&g_factory, riid, ppv);
}

HRESULT WINAPI DllCanUnloadNow(void) {
    return g_objectCount == 0 ? S_OK : S_FALSE;
}
