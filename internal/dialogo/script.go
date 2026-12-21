package dialogo

import (
	"encoding/base64"
	"strings"
	"unicode/utf16"
)

// csharp es la interop COM mínima de IFileOpenDialog (selector de carpetas moderno,
// el mismo de «subir archivo»). Devuelve la ruta elegida o null si se cancela.
const csharp = `
using System;
using System.Drawing;
using System.Runtime.InteropServices;
using System.Windows.Forms;

public static class AmnesiaDialogo {
  [ComImport, Guid("DC1C5A9C-E88A-4DDE-A5A1-60F82A20AEF7")] class FileOpenDialogCoClass {}

  [ComImport, Guid("43826D1E-E718-42EE-BC55-A1E261C37BFE"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
  interface IShellItem {
    void BindToHandler(IntPtr pbc, ref Guid bhid, ref Guid riid, out IntPtr ppv);
    void GetParent(out IShellItem ppsi);
    void GetDisplayName(uint sigdnName, [MarshalAs(UnmanagedType.LPWStr)] out string ppszName);
    void GetAttributes(uint sfgaoMask, out uint psfgaoAttribs);
    void Compare(IShellItem psi, uint hint, out int piOrder);
  }

  [ComImport, Guid("42F85136-DB7E-439C-85F1-E4075D135FC8"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
  interface IFileDialog {
    [PreserveSig] int Show(IntPtr hwndOwner);
    void SetFileTypes(uint cFileTypes, IntPtr rgFilterSpec);
    void SetFileTypeIndex(uint iFileType);
    void GetFileTypeIndex(out uint piFileType);
    void Advise(IntPtr pfde, out uint pdwCookie);
    void Unadvise(uint dwCookie);
    void SetOptions(uint fos);
    void GetOptions(out uint pfos);
    void SetDefaultFolder(IShellItem psi);
    void SetFolder(IShellItem psi);
    void GetFolder(out IShellItem ppsi);
    void GetCurrentSelection(out IShellItem ppsi);
    void SetFileName([MarshalAs(UnmanagedType.LPWStr)] string pszName);
    void GetFileName([MarshalAs(UnmanagedType.LPWStr)] out string pszName);
    void SetTitle([MarshalAs(UnmanagedType.LPWStr)] string pszTitle);
    void SetOkButtonLabel([MarshalAs(UnmanagedType.LPWStr)] string pszText);
    void SetFileNameLabel([MarshalAs(UnmanagedType.LPWStr)] string pszLabel);
    void GetResult(out IShellItem ppsi);
    void AddPlace(IShellItem psi, uint fdap);
    void SetDefaultExtension([MarshalAs(UnmanagedType.LPWStr)] string pszDefaultExtension);
    void Close(int hr);
    void SetClientGuid(ref Guid guid);
    void ClearClientData();
    void SetFilter(IntPtr pFilter);
  }

  [DllImport("shell32.dll", CharSet = CharSet.Unicode, PreserveSig = false)]
  static extern void SHCreateItemFromParsingName(string pszPath, IntPtr pbc, ref Guid riid, out IShellItem ppv);

  const uint FOS_PICKFOLDERS = 0x20, FOS_FORCEFILESYSTEM = 0x40, FOS_PATHMUSTEXIST = 0x800;
  const uint SIGDN_FILESYSPATH = 0x80058000;

  [DllImport("user32.dll")] static extern bool SetForegroundWindow(IntPtr h);
  [DllImport("user32.dll")] static extern bool SetWindowPos(IntPtr h, IntPtr after, int x, int y, int cx, int cy, uint flags);
  [DllImport("user32.dll")] static extern bool GetWindowRect(IntPtr h, out RECT r);
  [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr h);
  [DllImport("user32.dll")] static extern void keybd_event(byte vk, byte scan, uint flags, UIntPtr extra);
  [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetClassName(IntPtr h, System.Text.StringBuilder s, int n);
  [DllImport("user32.dll")] static extern bool EnumThreadWindows(uint tid, EnumProc fn, IntPtr l);
  [DllImport("kernel32.dll")] static extern uint GetCurrentThreadId();
  delegate bool EnumProc(IntPtr h, IntPtr l);
  struct RECT { public int L, T, R, B; }

  // El daemon corre en segundo plano y Windows no le deja tomar el foco: el diálogo
  // quedaría detrás del navegador. Una pulsación de Alt sintética levanta el bloqueo
  // de primer plano; luego se busca la ventana del diálogo (#32770 de este hilo) y se
  // pone TopMost, centrada y con foco.
  static void Desbloquear() {
    keybd_event(0x12, 0, 0, UIntPtr.Zero);
    keybd_event(0x12, 0, 2, UIntPtr.Zero);
  }

  static void Traer(uint hilo) {
    var t = new System.Threading.Thread(() => {
      for (int i = 0; i < 100; i++) {
        System.Threading.Thread.Sleep(50);
        IntPtr hallada = IntPtr.Zero;
        EnumThreadWindows(hilo, (h, l) => {
          var c = new System.Text.StringBuilder(32);
          GetClassName(h, c, 32);
          if (c.ToString() == "#32770" && IsWindowVisible(h)) { hallada = h; return false; }
          return true;
        }, IntPtr.Zero);
        if (hallada == IntPtr.Zero) continue;
        RECT r; GetWindowRect(hallada, out r);
        var a = Screen.PrimaryScreen.WorkingArea;
        int w = r.R - r.L, hh = r.B - r.T;
        SetWindowPos(hallada, new IntPtr(-1), a.Left + (a.Width - w) / 2, a.Top + (a.Height - hh) / 2, 0, 0, 0x0001 | 0x0040);
        Desbloquear();
        SetForegroundWindow(hallada);
        return;
      }
    });
    t.IsBackground = true;
    t.Start();
  }

  public static string Elegir(string inicial, string titulo) {
    using (var dueno = new Form()) {
      var a = Screen.PrimaryScreen.WorkingArea;
      dueno.FormBorderStyle = FormBorderStyle.None;
      dueno.ShowInTaskbar = false;
      dueno.TopMost = true;
      dueno.Opacity = 0;
      dueno.StartPosition = FormStartPosition.Manual;
      dueno.Location = new Point(a.Left + a.Width / 2, a.Top + a.Height / 2);
      dueno.Size = new Size(1, 1);
      dueno.Show();
      Desbloquear();
      SetForegroundWindow(dueno.Handle);
      Traer(GetCurrentThreadId());
      var dlg = (IFileDialog)new FileOpenDialogCoClass();
      try {
        uint op; dlg.GetOptions(out op);
        dlg.SetOptions(op | FOS_PICKFOLDERS | FOS_FORCEFILESYSTEM | FOS_PATHMUSTEXIST);
        dlg.SetTitle(titulo);
        if (!string.IsNullOrEmpty(inicial)) {
          try {
            var iid = new Guid("43826D1E-E718-42EE-BC55-A1E261C37BFE");
            IShellItem it; SHCreateItemFromParsingName(inicial, IntPtr.Zero, ref iid, out it);
            dlg.SetFolder(it);
          } catch (Exception) { /* sin carpeta inicial: el diálogo usa la suya */ }
        }
        if (dlg.Show(dueno.Handle) != 0) return null; // cancelado
        IShellItem res; dlg.GetResult(out res);
        string ruta; res.GetDisplayName(SIGDN_FILESYSPATH, out ruta);
        return ruta;
      } finally { Marshal.ReleaseComObject(dlg); }
    }
  }
}
`

const plantilla = `$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false
$solo = %SOLO%
$inicial = '%INICIAL%'
$src = @'
%CSHARP%
'@
Add-Type -TypeDefinition $src -Language CSharp -ReferencedAssemblies System.Windows.Forms,System.Drawing
if ($solo) { Write-Output 'compilado'; exit 0 }
$r = [AmnesiaDialogo]::Elegir($inicial, 'Elegir la raíz del workspace')
if ($r) { [Console]::Out.Write($r) }
`

// Script arma el PowerShell que abre el diálogo en la carpeta inicial (ruta de
// Windows, puede ir vacía). Con soloCompilar compila la interop, imprime
// «compilado» y sale sin mostrar nada.
func Script(inicial string, soloCompilar bool) string {
	solo := "$false"
	if soloCompilar {
		solo = "$true"
	}
	return strings.NewReplacer(
		"%SOLO%", solo,
		"%INICIAL%", strings.ReplaceAll(inicial, "'", "''"),
		"%CSHARP%", csharp,
	).Replace(plantilla)
}

// Codificar devuelve el script en base64 de UTF-16LE, la forma de -EncodedCommand.
func Codificar(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 0, len(u)*2)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}
