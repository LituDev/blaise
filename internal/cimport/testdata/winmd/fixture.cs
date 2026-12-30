// A small assembly laid out as Windows.Win32.winmd is (the Win32 metadata
// project): attributes in Windows.Win32.Foundation.Metadata, typedef structs
// for HANDLE and BOOL, enums, and P/Invoke methods on static Apis classes.
// It is the test input of the winmd reader; build.ps1 compiles it with the
// .NET Framework's csc.exe on Windows.

using System;
using System.Runtime.InteropServices;

namespace Windows.Win32.Foundation.Metadata
{
    [AttributeUsage(AttributeTargets.Struct)]
    public sealed class NativeTypedefAttribute : Attribute { }

    [AttributeUsage(AttributeTargets.Struct)]
    public sealed class RAIIFreeAttribute : Attribute { public RAIIFreeAttribute(string free) { } }

    [AttributeUsage(AttributeTargets.Parameter)]
    public sealed class ConstAttribute : Attribute { }

    [AttributeUsage(AttributeTargets.All)]
    public sealed class DocumentationAttribute : Attribute { public DocumentationAttribute(string url) { } }
}

namespace Windows.Win32.Foundation
{
    using Windows.Win32.Foundation.Metadata;

    [NativeTypedef, RAIIFree("CloseHandle")]
    public struct HANDLE { public IntPtr Value; }

    [NativeTypedef]
    public struct HMODULE { public IntPtr Value; }

    [NativeTypedef]
    public struct BOOL { public int Value; }

    [NativeTypedef]
    public unsafe struct PWSTR { public char* Value; }

    [NativeTypedef]
    public unsafe struct PCSTR { public byte* Value; }

    public struct RECT { public int left; public int top; public int right; public int bottom; }

    public static unsafe class Apis
    {
        [DllImport("KERNEL32.dll", ExactSpelling = true, SetLastError = true)]
        [Documentation("https://learn.microsoft.com/windows/win32/api/handleapi/nf-handleapi-closehandle")]
        public static extern BOOL CloseHandle(HANDLE hObject);
    }
}

namespace Windows.Win32.System.Threading
{
    using Windows.Win32.Foundation;
    using Windows.Win32.Foundation.Metadata;

    public enum WAIT_EVENT : uint { WAIT_OBJECT_0 = 0, WAIT_ABANDONED = 128, WAIT_TIMEOUT = 258, WAIT_FAILED = 0xFFFFFFFF }

    public static unsafe class Apis
    {
        [DllImport("KERNEL32.dll", ExactSpelling = true, SetLastError = true)]
        public static extern HANDLE CreateEventW([In] RECT* lpEventAttributes, BOOL bManualReset, BOOL bInitialState, [In, Const] PWSTR lpName);

        [DllImport("KERNEL32.dll", ExactSpelling = true, SetLastError = true)]
        public static extern BOOL SetEvent([In] HANDLE hEvent);

        [DllImport("KERNEL32.dll", ExactSpelling = true)]
        [Documentation("https://learn.microsoft.com/windows/win32/api/sysinfoapi/nf-sysinfoapi-gettickcount64")]
        public static extern ulong GetTickCount64();

        [DllImport("KERNEL32.dll", ExactSpelling = true, SetLastError = true)]
        public static extern WAIT_EVENT WaitForSingleObject([In] HANDLE hHandle, [In] uint dwMilliseconds);

        [DllImport("KERNEL32.dll", ExactSpelling = true)]
        public static extern void Sleep([In] uint dwMilliseconds);

        [DllImport("KERNEL32.dll", ExactSpelling = true, SetLastError = true)]
        public static extern uint GetModuleFileNameW([In] HMODULE hModule, [Out] PWSTR lpFilename, [In] uint nSize);

        [DllImport("KERNEL32.dll", ExactSpelling = true, SetLastError = true)]
        public static extern BOOL GetHandleInformation([In] HANDLE hObject, [Out] uint* lpdwFlags);

        [DllImport("KERNEL32.dll", ExactSpelling = true)]
        public static extern int MulDiv(int nNumber, int nNumerator, int nDenominator);

        [DllImport("KERNEL32.dll", ExactSpelling = true)]
        public static extern double FakeRatio([In] float x, [In] short y, [In] sbyte z, [In] byte w, [In] long v, [In] UIntPtr u);
    }
}
