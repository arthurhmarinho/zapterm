Name:           zapterm
Version:        0.2.0
Release:        1%{?dist}
Summary:        Cliente não oficial de WhatsApp para o terminal
License:        GPL-3.0-or-later
URL:            https://github.com/arthurhmarinho/zapterm
Source0:        %{url}/archive/refs/tags/v%{version}.tar.gz

BuildRequires:  golang >= 1.26

Recommends:     wl-clipboard
Recommends:     xclip
Recommends:     mpv
Recommends:     gstreamer1
Recommends:     gstreamer1-plugins-base
Recommends:     gstreamer1-plugins-good
Recommends:     gstreamer1-plugins-bad-free
Recommends:     xdg-desktop-portal-gtk

Suggests:       kitty
Suggests:       whisper-cpp

%description
Cliente não oficial de WhatsApp para o terminal, com daemon em segundo plano,
imagens e figurinhas inline (Kitty, Ghostty, WezTerm e Konsole), áudio via
GStreamer e notificações D-Bus.

%prep
%autosetup -n %{name}-%{version}

%build
export CGO_ENABLED=0
go build -trimpath \
  -ldflags="-s -w -X github.com/arthurhmarinho/zapterm/internal/buildinfo.Version=v%{version}" \
  -o %{name} ./cmd/zapterm

%install
install -Dm755 %{name} %{buildroot}%{_bindir}/%{name}
install -Dm644 packaging/zapterm.desktop %{buildroot}%{_datadir}/applications/zapterm.desktop
install -Dm644 packaging/zapterm.svg %{buildroot}%{_datadir}/icons/hicolor/scalable/apps/zapterm.svg
install -Dm644 packaging/zapterm.service %{buildroot}%{_userunitdir}/zapterm.service
install -Dm644 packaging/io.github.arthurhmarinho.zapterm.metainfo.xml %{buildroot}%{_datadir}/metainfo/io.github.arthurhmarinho.zapterm.metainfo.xml

%files
%license LICENSE
%doc README.md
%{_bindir}/%{name}
%{_datadir}/applications/zapterm.desktop
%{_datadir}/icons/hicolor/scalable/apps/zapterm.svg
%{_userunitdir}/zapterm.service
%{_datadir}/metainfo/io.github.arthurhmarinho.zapterm.metainfo.xml

%changelog
* Sat Dec 20 2026 Arthur H Marinho <ykhalloween4@gmail.com> - 0.2.0-1
- Spec inicial para Fedora COPR
