# FyClip RPM spec. The payload (built binary + data files) is
# staged by build-rpm.sh into SOURCES/fyclip-<version>-payload.tar.gz;
# this spec just installs that tree into the buildroot. The Version:
# tag is stamped from the release version by build-rpm.sh.
Name:           fyclip
Version:        2.10.1
Release:        1
Summary:        Advanced Clipboard Manager
License:        MIT
URL:            https://github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager
Source0:        fyclip-%{version}-payload.tar.gz
Requires:       mesa-libGL, libX11, libXcursor, libXrandr, libXinerama, libXi, libxkbcommon, gtk3, xclip

%description
FyClip is a powerful, feature-rich clipboard manager built with Go and Fyne.
It automatically saves text, images, HTML, and files from the clipboard,
with encrypted storage, search, snippets, backup/restore, and a quick
paste panel.

%prep
mkdir -p payload
tar -xzf %{SOURCE0} -C payload

%install
rm -rf %{buildroot}
cp -a payload/. %{buildroot}/

%post
/bin/sh -c 'command -v gtk-update-icon-cache >/dev/null 2>&1 && gtk-update-icon-cache -q %{_datadir}/icons/hicolor || true'
/bin/sh -c 'command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database -q %{_datadir}/applications || true'

%postun
/bin/sh -c 'command -v gtk-update-icon-cache >/dev/null 2>&1 && gtk-update-icon-cache -q %{_datadir}/icons/hicolor || true'
/bin/sh -c 'command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database -q %{_datadir}/applications || true'

%clean
rm -rf %{buildroot}

%files
%{_bindir}/fyclip
%{_datadir}/applications/com.sarwar.fyclip.desktop
%{_datadir}/metainfo/com.sarwar.fyclip.metainfo.xml
%{_datadir}/icons/hicolor/*/apps/com.sarwar.fyclip.png
%{_datadir}/fyclip/
%{_mandir}/man1/fyclip.1*
%license %{_datadir}/licenses/fyclip/Licence
%doc %{_datadir}/doc/fyclip/README.md

%changelog
* Wed Dec 30 2026 Sarwar Hossain <sarwarhridoy4@gmail.com> - 2.10.1-1
- Initial RPM packaging via build-rpm.sh
