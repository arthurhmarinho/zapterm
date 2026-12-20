# Publicação nos repositórios das distros

Guia operacional enxuto para cada canal de distribuição do `zapterm`.

## 1. APT (Debian / Ubuntu / Linux Mint)

Já automatizado no release via branch `gh-pages` + secret `APT_GPG_KEY`.

- **Checklist antes do próximo release:**
  - Fazer backup offline da chave privada GPG correspondente ao `APT_GPG_KEY`.
  - Incluir nas notas do release o aviso de que a **migração 21** apaga o conteúdo guardado das mensagens apagadas (recomendar backup de `~/.local/share/zapterm/`).

## 2. AUR (`zapterm-bin`)

O `.goreleaser.yaml` já gera e publica o `PKGBUILD` de `zapterm-bin` automaticamente quando `AUR_KEY` está configurado.

1. Gere uma chave SSH dedicada (sem passphrase) e adicione a pública na sua conta em https://aur.archlinux.org/account/.
2. Adicione a chave privada como secret `AUR_KEY` no repositório do GitHub (Settings → Secrets and variables → Actions).
3. Na próxima tag `vX.Y.Z`, o release publica no AUR automaticamente.

## 3. Fedora COPR

O arquivo `packaging/zapterm.spec` está pronto para builds automáticos via webhook no COPR.

1. Em https://copr.fedorainfracloud.org/, crie um projeto chamado `zapterm` (chroot `fedora-rawhide-x86_64`, `fedora-42-x86_64`, `fedora-42-aarch64`, etc.).
2. Em **Packages → Add Package → SCM**:
   - Clone URL: `https://github.com/arthurhmarinho/zapterm.git`
   - Spec File: `packaging/zapterm.spec`
   - Build SRPM with: `rpkg`
3. Atualize `Version:` no `packaging/zapterm.spec` ao cortar uma tag e dispare o build (ou habilite auto-rebuild via webhook do GitHub).

## 4. Void Linux (`void-packages`)

O template em `packaging/void/template` segue o padrão do `void-linux/void-packages`.

1. No clone do `void-packages`, copie `packaging/void/template` para `srcpkgs/zapterm/template`.
2. Atualize `version=` e o `checksum=` (SHA-256 do tarball `vX.Y.Z.tar.gz`).
3. Valide o empacotamento:
   ```sh
   ./xbps-src pkg zapterm
   xlint srcpkgs/zapterm/template
   ```
4. Teste a instalação local com `xi zapterm`, rode `zapterm doctor` e abra PR em `void-linux/void-packages`.
