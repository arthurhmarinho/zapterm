<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/logo-dark.svg">
    <img src="docs/logo-light.svg" alt="zapterm" height="64">
  </picture>
</h1>

WhatsApp no terminal. Lista de conversas, balões, fotos e figurinhas
desenhadas no próprio terminal (kitty, ghostty, wezterm ou konsole), áudio,
notificações e atalhos de teclado, com o visual do WhatsApp Web e as cores do
seu tema.

![zapterm em modo demonstração](docs/demo.png)

> **Aviso:** o zapterm é um cliente **não oficial**. Ele se conecta como um
> "aparelho conectado", do mesmo jeito que o WhatsApp Web, pela biblioteca
> [whatsmeow](https://github.com/tulir/whatsmeow). Usar cliente não oficial
> viola os Termos de Serviço do WhatsApp, e a Meta pode banir o número.
> Com uso pessoal normal o risco é baixo, mas não é zero. Não use para
> mandar mensagem em massa nem para automação.

> **Versão:** este README descreve a `main`. A última versão publicada
> (v0.1.1) ainda não tem: chamadas de voz, a seção Status, o botão de gravar
> áudio, mensagens não enviadas guardadas (tentar de novo, editar,
> descartar), contatos da agenda na busca, rascunhos que ficam e notificação
> de reação. Para ter tudo já:
> `go install github.com/arthurhmarinho/zapterm/cmd/zapterm@main`.

## Instalação rápida

- **Ubuntu, Mint, Debian:** baixe o `.deb` em
  [Releases](https://github.com/arthurhmarinho/zapterm/releases) e dê dois cliques.
- **Qualquer distro:**
  `curl -fsSL https://raw.githubusercontent.com/arthurhmarinho/zapterm/main/install.sh | sh`
- **Pelo Go:** `go install github.com/arthurhmarinho/zapterm/cmd/zapterm@latest`

Depois, rode `zapterm` (veja [Primeiro uso](#primeiro-uso)). Os detalhes estão
em [Instalação](#instalação).

## O que ele faz

### Conversas e busca

- Lista com fotos de perfil (inclusive de canais, atualizadas na hora), fixados
  e não lidas.
- Filtros `alt+1…6`: Tudo, Não lidas, Grupos, Canais, ★ favoritas e ☰ listas do
  celular. Há também as arquivadas.
- Busca por nome e pelo texto das mensagens, sem diferenciar acento e
  maiúscula. Ela pula para a mensagem achada.
- Filtros na busca: `tipo:pdf`, `tipo:foto`, `tipo:link`, `tipo:enquete`…,
  `data:12/10`, `data:hoje`, `data:ontem`, `antes:1/10`, `depois:1/9`. Valem
  juntos ou com texto: `contrato tipo:pdf depois:1/9`.
- A busca também acha contatos da agenda sem conversa. Digitar um número abre
  uma conversa nova.
- Fixar, arquivar, silenciar e marcar como lida, sincronizado com o celular.
- **Eu** (`alt+y`): foto, nome, recado, novo grupo ou canal e privacidade da
  conta (visto por último, online, foto, status, confirmação de leitura, quem te
  põe em grupos, chamadas de desconhecidos).
- **Desconectar** (em Eu) tira este computador de *Aparelhos conectados* e volta
  ao login. As mensagens guardadas aqui ficam.

### Mensagens

- Responder com citação, reagir (❤️ 👍 😂 😮 😢 🙏 ou qualquer emoji), copiar,
  editar, apagar para todos e encaminhar.
- Formatação do WhatsApp (*negrito*, _itálico_, ~riscado~, `código`) e links
  clicáveis.
- Mensagens editadas e apagadas, tracinhos de entregue e lido, "digitando…",
  online e visto por último.
- Rascunhos: o texto continua em cada conversa quando você fecha e abre de novo
  (`~/.local/share/zapterm/drafts-<número>.json`, só seu usuário lê). Some ao
  enviar e ao desconectar.
- O que não saiu fica guardado: dá para tentar de novo, editar ou descartar.
- Nada some calado: botões, listas, produtos, pedidos, convites de grupo,
  pagamentos e outros tipos aparecem como texto ou marcador. O que ainda não
  deu para decifrar fica como "aguardando esta mensagem".

### Mídia e envio

- Fotos, figurinhas (inclusive animadas) e miniaturas de vídeo dentro do balão,
  pelo protocolo gráfico do kitty (Kitty, Ghostty, WezTerm e Konsole).
- Foto abre em tela cheia. Vídeo e PDF abrem no seu player e leitor.
- Envio de texto, print colado, qualquer arquivo pelo seletor nativo, suas
  figurinhas favoritas do celular e mensagem de voz gravada no microfone.
- Central de mídia (`alt+g`): fotos, vídeos, docs, links e áudios de todas as
  conversas, separados por mês. Mídia antiga sem prévia é pedida ao celular.

### Grupos, comunidades e canais

- Marcar com `@` (ou `@todos`) e ver as menções em destaque. Menção a você
  notifica mesmo em grupo silenciado.
- Quem entra, sai, vira admin ou muda o grupo aparece numa linha discreta. Em
  grupo só de admins, a caixa de escrita fica bloqueada e diz por quê.
- Perfil do contato ou grupo (clique no cabeçalho): foto grande, número e
  recado, ou descrição e participantes, mais a mídia da conversa.
- Criar grupo (Eu → Novo grupo) e administrar: nome, descrição, foto,
  participantes, permissões e pedidos de entrada.
- Admin torna e tira admin, remove participantes e cuida do link de convite
  (copiar, mostrar o QR, redefinir).
- Link `chat.whatsapp.com` recebido mostra o grupo e oferece entrar.
- Admin apaga para todos a mensagem de um membro.
- Comunidades: os grupos aparecem como "Comunidade › Grupo" e ficam juntos no
  filtro Grupos.
- Canais: explorar os recomendados, seguir, abrir por link e criar o seu (em
  Eu). O diretório usa uma API interna do WhatsApp e pode parar de funcionar.

### Status, chamadas e transcrição

- **Status** (`alt+r`): o seu, os recentes, os vistos e os silenciados. Dá para
  responder, publicar texto, foto ou vídeo MP4 (antes mostra quem vai ver),
  ver quem viu o seu e apagar. O "visto" respeita `read_receipts`.
- **Chamadas de voz** (experimental, desligado por padrão):
  [ligar e atender pelo computador](#chamadas-de-voz-experimental).
- **Transcrição de áudio** (opcional): com o
  [whisper.cpp](https://github.com/ggerganov/whisper.cpp) e um modelo
  `ggml-*.bin` em `~/.local/share/zapterm/whisper/`, o menu do áudio ganha
  "Transcrever". Nada sai da sua máquina.

### Integração com o desktop

- Notificações com a foto do contato, inclusive de reação. Respeitam chats
  silenciados e arquivados e não avisam do chat que você está vendo.
- A notificação de reação também respeita `notify_preview`.
- Clicar na notificação abre o chat (e o zapterm, se estiver fechado). Servidores com resposta embutida
  (Noctalia, Plasma) deixam responder por ela.
- Widget da [barra do Noctalia](noctalia/zapterm/README.md) com o número de
  conversas não lidas.
- Em outras barras, `zapterm unread --json` dá o mesmo resumo.
- Janela com classe e título próprios, para regras do compositor (veja
  [Requisitos](#requisitos)).

## Como funciona

Dois processos: um **daemon** fica conectado ao WhatsApp o tempo todo
(notificações chegam mesmo com a tela fechada) e guarda conversas num
SQLite local. A **TUI** fala com ele por um socket Unix e sobe o daemon
sozinha se ele não estiver rodando.

Seus dados ficam só na sua máquina:

| O quê | Onde |
|---|---|
| Sessão do WhatsApp e conversas | `~/.local/share/zapterm/` |
| Fotos, áudios, figurinhas e avatares baixados (pode apagar) | `~/.cache/zapterm/` |
| Log do daemon | `~/.local/share/zapterm/daemon.log` |

Privacidade: o daemon só aparece **online** para os outros enquanto a TUI
está aberta e com a janela em foco num chat, como o WhatsApp Web. Abrir um
chat marca as mensagens como lidas, como no app.

## Requisitos

Feito e testado no Linux, em Wayland (Sway, Hyprland, Niri, KDE Plasma…) e no
X11 (i3, Cinnamon, GNOME, XFCE, MATE…). Imagens e figurinhas inline funcionam
no **kitty**, **ghostty**, **wezterm** e **konsole**; em qualquer outro
terminal elas viram texto. O foco automático ao clicar na notificação usa
`swaymsg`, `hyprctl`, `niri`, `i3-msg`, `kdotool` (KDE Wayland) ou `xdotool`
(X11). Os pacotes `.deb`, `.rpm` e do Arch recomendam GStreamer, `wl-clipboard`,
`xclip` e `mpv`, e apenas **sugerem** o kitty para respeitar o terminal que
você já usa.

| Para | Precisa de |
|---|---|
| Fotos e figurinhas no terminal | kitty, ghostty, wezterm ou konsole (em outro terminal elas viram texto; `ZAPTERM_IMAGES=1` força) |
| Ícones | uma [Nerd Font](https://www.nerdfonts.com) (`ZAPTERM_NERDFONT=0` troca por texto) |
| Áudio (ouvir e gravar) | GStreamer com os plugins base, good e de Opus; PipeWire ou PulseAudio |
| Copiar e colar (inclusive print) | `wl-clipboard` no Wayland, `xclip` no X11 |
| Anexar arquivo | `xdg-desktop-portal` com um backend (gtk, gnome, kde…) |
| Notificações | um servidor de notificação no D-Bus (mako, dunst, swaync, o do Cinnamon…); o zapterm fala direto com ele, não usa o `notify-send` |
| Transcrever áudio (opcional) | `whisper-cli` do whisper.cpp e um modelo ggml |
| Vídeo e PDF | mpv/vlc/celluloid e zathura/sioyek/evince (usa o primeiro instalado) |

O binário é estático (o SQLite não usa cgo): não precisa de compilador C
nem de nada instalado só para abrir. O resto da tabela é o que liga cada
recurso; `zapterm doctor` confere o que o seu sistema tem e diz o pacote do
que falta no Arch, no Debian/Ubuntu e no Fedora.

A janela tem a classe "zapterm" quando vem do `zapterm launch`, do atalho do
menu ou do clique na notificação, não de um `zapterm` digitado num terminal já
aberto. O título é sempre "zapterm" ou "zapterm (N)" e serve para regras por
título.

## Instalação

**Ubuntu, Linux Mint, Debian** (sem digitar comando nenhum):

1. Na página de [Releases](https://github.com/arthurhmarinho/zapterm/releases),
   baixe o `.deb` do seu computador (`amd64` na maioria; `arm64` em Raspberry
   Pi e similares).
2. Dê dois cliques nele e clique em **Instalar**.
3. Abra o **zapterm** pelo menu de aplicativos (em Rede ou Internet).

O pacote recomenda o que o zapterm usa (kitty, GStreamer, xclip, mpv…), e o
instalador costuma trazer tudo junto; se faltar algo, `zapterm doctor` diz o
quê. Ele também registra o repositório do zapterm no apt. Por isso as **atualizações chegam
pelo Gerenciador de Atualizações**, junto com as do resto do sistema, sem
você baixar nada de novo. Pelo terminal dá o mesmo:
`sudo apt install ./zapterm_*.deb` na primeira vez e
`sudo apt update && sudo apt upgrade` depois.

**Fedora** (e outras com rpm): baixe o `.rpm` em Releases e instale com
`sudo dnf install ./zapterm*.rpm`. Para atualizar, baixe o novo (ou use o
`install.sh` abaixo).

**Arch**: baixe o `.pkg.tar.zst` em Releases e rode
`sudo pacman -U ./zapterm*.pkg.tar.zst` (ou use o `install.sh` abaixo).

**Qualquer distro** (baixa o binário da última versão, confere o sha256 e
instala em `~/.local/bin`; `ZAPTERM_BIN=/outra/pasta` muda o destino). O
`install.sh` também põe o atalho do menu e o ícone em `~/.local/share` (ou
`$XDG_DATA_HOME`):

```sh
curl -fsSL https://raw.githubusercontent.com/arthurhmarinho/zapterm/main/install.sh | sh
```

**Pelo Go** (só precisa do Go 1.26 ou mais novo, sem compilador C):

```sh
go install github.com/arthurhmarinho/zapterm/cmd/zapterm@latest
```

O binário vai para `~/go/bin` (ou o `GOBIN`). Se `zapterm` não for
encontrado, ponha a pasta em que ele foi instalado no PATH. No fish:

```fish
fish_add_path -g $HOME/go/bin
```

No bash/zsh: `export PATH="$HOME/go/bin:$PATH"` no `~/.bashrc` ou `~/.zshrc`.

Depois de instalar, rode:

```sh
zapterm doctor
```

Ele lista o que está ok e o que falta (GStreamer, xclip ou wl-clipboard,
servidor de notificação…), com o pacote de cada distro. Não muda nada no
sistema.

### Atualizar

- **.deb:** pelo Gerenciador de Atualizações (ou `sudo apt update && sudo apt
  upgrade`). Se você removeu o repositório do zapterm do apt, baixe o `.deb`
  novo e instale por cima.
- **Os outros métodos:** repita o que você usou (o `curl … | sh`, o pacote
  novo com `dnf` ou `pacman`, ou o `go install`).

O daemon que estava rodando é trocado pelo da versão nova sozinho, na
próxima vez que você abrir o zapterm (o `install.sh` já o reinicia na hora;
ou rode `zapterm restart`). Uma TUI que estava aberta durante a atualização
avisa para ser fechada e aberta de novo. `zapterm version` mostra a versão
em uso.

### Desinstalar

Antes, se quiser tirar o computador dos aparelhos conectados, use Eu
(`alt+y`) → **Desconectar**. Depois, rode `zapterm stop`.

- **.deb:** `sudo apt remove zapterm`. Com `sudo apt purge zapterm`, o
  repositório do apt sai junto.
- **rpm:** `sudo dnf remove zapterm`.
- **Arch:** `sudo pacman -R zapterm`.
- **install.sh:** apague `~/.local/bin/zapterm`,
  `~/.local/share/applications/zapterm.desktop` e
  `~/.local/share/icons/hicolor/scalable/apps/zapterm.svg`.
- **go install:** apague `~/go/bin/zapterm` (ou o do `GOBIN`).

Os seus dados ficam em `~/.local/share/zapterm/` (sessão e conversas),
`~/.cache/zapterm/` e `~/.config/zapterm/`. Apague essas pastas para não
deixar nada.

## Primeiro uso

```sh
zapterm
```

Sem sessão, a própria TUI mostra a tela de login: escaneie o QR code no
celular (**WhatsApp → Aparelhos conectados → Conectar um aparelho**) ou
aperte `tab` e digite o número para receber um código de 8 letras, que vai
em **Conectar com número de telefone**. O QR se renova sozinho. Pareou, a
lista aparece e o histórico chega nos próximos minutos.

Se preferir parear fora da TUI, `zapterm login` mostra o QR no terminal
(`zapterm login --telefone 5584999999999` mostra o código de 8 letras) e
fica rodando: deixe até o log parar de mostrar `history sync`. Depois:

```sh
zapterm
```

Trocar de conta não mistura as conversas: ao parear um número diferente do
anterior, o banco antigo vira `~/.local/share/zapterm/zapterm-<número>.db` e
o zapterm começa vazio.

Para ver sem conta nenhuma, com conversas inventadas:

```sh
zapterm demo          # a TUI inteira, com dados inventados
zapterm demo --login  # começando pela tela de login (QR de mentira)
```

### Subir o daemon com a sessão

Assim as notificações chegam sem abrir a TUI.

**Sway**, em `~/.config/sway/config`:

```
exec zapterm daemon
```

**Hyprland**, em `hyprland.conf`:

```
exec-once = zapterm daemon
```

**Hyprland com config em Lua:**

```lua
hl.on("hyprland.start", function() hl.exec_cmd("zapterm daemon") end)
```

**Qualquer DE (GNOME, KDE, Cinnamon, XFCE, MATE, LXQt), com ou sem systemd:**

```sh
zapterm autostart on      # cria ~/.config/autostart/zapterm-daemon.desktop
zapterm autostart status  # confere se está ativo
zapterm autostart off     # desativa
```

**systemd (usuário),** se o pacote instalou a unit:

```sh
systemctl --user enable --now zapterm
```

A sessão pode não ler o PATH do seu shell. Se ela não achar o `zapterm`, use o
caminho completo que `command -v zapterm` mostra.

## Atalhos

O campo de escrita fica sempre ativo, como no Claude Code: é só digitar.
O mouse também funciona (clique, botão direito para o menu da mensagem ou do
chat, roda, `shift`+clique abre link). `F1` (ou `alt+h`) mostra todos os
atalhos. Eles podem ser trocados no [config](#configuração).

### Navegar

| Tecla | Faz |
|---|---|
| `↑` `↓` | chats na lista, ou mensagens na conversa |
| `tab` | troca entre lista e conversa |
| `pgup` `pgdn` | rolar a conversa |
| `ctrl+p` | pesquisar conversa, contato da agenda ou texto (ou digite um número para conversa nova) |
| `tipo:` `data:` | filtros da busca: `tipo:pdf`, `tipo:foto`, `data:12/10`, `data:hoje`, `antes:`, `depois:` |
| `ctrl+f` | procurar nesta conversa: `enter`/`↑` vai ao mais antigo, `↓` ao mais novo |
| `alt+↑` / `alt+↓` | abre a conversa de cima / de baixo na lista |
| `alt+n` | abre a próxima conversa com não lidas |
| `alt+1`…`alt+6` | filtros: Tudo, Não lidas, Grupos, Canais, ★ favoritas, ☰ listas do celular |
| `alt+a` | arquivadas |
| `alt+g` | central de mídia; `ctrl+g` mostra o item na conversa |
| `alt+r` | seção Status (ou clique no título): `↑`/`↓` pessoa, `←`/`→` status, `r` responde, `n` texto, `f` foto ou vídeo |
| `v` / `alt+d` | no seu status: quem viu / apagar para todos |
| `alt+i` | perfil do contato ou grupo (ou clique no cabeçalho) |
| `alt+e` no perfil | administrar o grupo: nome, descrição, foto, adicionar, permissões, pedidos |
| `alt+o` / `alt+c` no perfil do grupo | grupos da comunidade / link de convite |
| `↓` `enter` no perfil do grupo | escolhe um participante e abre as ações |
| `enter` / `alt+enter` no Novo grupo | marca uma pessoa / pede o nome do grupo |
| `alt+y` | Eu: foto, nome, recado, privacidade, novo grupo ou canal, desconectar (ou clique na sua foto no topo) |
| `alt+m` | menu do chat: fixar, arquivar, silenciar, marcar como (não) lida, temporárias, bloquear, sair do grupo, limpar, apagar e listas do celular (ou botão direito) |
| `alt+l` / `alt+b` / `alt+u` | chamada: atender / recusar ou desligar / mudo |
| `alt+t` | ligar para a pessoa (duas vezes confirma; `[calls]` no config) |
| `esc` | cancela o que estiver aberto |
| `ctrl+c` | limpa o campo; vazio, duas vezes, sai |
| `F1` `alt+h` | todos os atalhos |

### Mensagens

Valem para a mensagem selecionada.

| Tecla | Faz |
|---|---|
| `ctrl+r` | responder |
| `ctrl+e` | reagir: 1–6 as rápidas, ou digite o nome de qualquer emoji (`fogo` → 🔥) |
| `ctrl+o` | abrir foto, vídeo, documento, link, ou tocar áudio; na enquete vota, no evento responde Vou / Talvez / Não vou |
| `alt+c` `alt+e` | copiar / editar (sua, até 15 min) |
| `ctrl+↑` | editar a sua última mensagem |
| `alt+.` | menu da mensagem: responder, responder em privado, reagir, abrir, copiar, editar, encaminhar, apagar (ou botão direito) |
| `alt+d` | apagar: para você ou para todos; `alt+z` desfaz o "para mim" por 5 s |
| `alt+w` | encaminhar: na busca, `enter` marca até 5 conversas e `alt+w` envia |
| `shift+↑` / `shift+↓` | seleciona várias: `alt+c` copia, `alt+w` encaminha, `alt+d` apaga para você |
| `alt+p` | pula para a mensagem fixada; fixar e desafixar ficam no menu |
| `alt+s` | favoritar / desfavoritar; `alt+5` lista as favoritas |
| `enter` | com o campo vazio, numa mensagem não enviada: tenta de novo |
| `alt+j` / `alt+k` | mensagem não enviada: volta para o campo / descarta |

### Escrever e enviar

| Tecla | Faz |
|---|---|
| `enter` | envia (com o campo vazio na lista, abre o chat) |
| `shift+enter` | nova linha |
| `@` em grupo | marca alguém (autocompleta); `@todos` marca todo mundo (em grupo com mais de 32, só admin) |
| `:nome` | emoji pelo nome: `:kkk` → 😂, `:cora` → ❤️ (português ou inglês) |
| `ctrl+v` | colar print (ou texto) |
| `alt+f` ou o clipe | anexar: foto ou vídeo, arquivo, figurinha, enquete, evento, contato |
| painel de envio | `alt+q` HD · `alt+t` como figurinha · `alt+o` visualização única; o seletor aceita vários arquivos, e arrastar arquivos para o kitty também anexa |
| `/` no campo vazio | os mesmos como comandos: `/foto`, `/arquivo`, `/figurinha`, `/enquete`, `/evento`, `/contato` (`esc` manda o texto como está) |
| `ctrl+s` | figurinhas (favoritas do celular; `tab` troca para as recentes) |

### Áudio

| Tecla | Faz |
|---|---|
| `ctrl+t` ou o microfone | gravar mensagem de voz; clicar de novo envia (`p` pausa e continua; espaço para e deixa ouvir antes de enviar) |
| `ctrl+o` no áudio | toca / pausa (com mpv instalado; sem ele, toca do começo ao fim) |
| `alt+v` | velocidade: 1×, 1,5×, 2× |
| `←` / `→` | com áudio tocando e o campo vazio, volta / avança 5 s |
| `alt+x` | para o áudio |

## Configuração

```sh
zapterm config
```

Cria `~/.config/zapterm/config.toml` todo comentado, com os valores padrão, e
mostra o caminho. Sem o arquivo, vale o padrão.

- **[privacy]**: tracinho azul (`read_receipts`), online e "digitando…"
  (`show_online`), notificações (`notifications`), texto na notificação
  (`notify_preview`), aviso de menção em grupo silenciado
  (`notify_muted_mentions`) e prévia dos links que você envia (`link_previews`:
  para montá-la, o zapterm abre a página do seu computador).
- **[interface]**: `images`, `nerd_font`, `list_width`, `enter_sends`,
  `notify_sound` e `terminal` (o terminal que o clique abre; a classe `zapterm`
  entra sozinha nos terminais conhecidos).
- **[colors]**: destaque, balões, painéis e outros (número ANSI ou hex).
- **[apps]**: programa para vídeo, PDF, imagem e links.
- **[keys]**: trocar atalhos (a ajuda e o rodapé acompanham).
- **[calls]**: ligar e atender chamadas de voz ([abaixo](#chamadas-de-voz-experimental)).
- **[transcription]**: comando, modelo e idioma do whisper.cpp.

Mudanças valem ao reabrir o zapterm. As de privacidade e de chamadas também
pedem `zapterm restart`.

### Variáveis de ambiente

| Variável | Efeito |
|---|---|
| `ZAPTERM_NERDFONT=0` | ícones viram texto |
| `ZAPTERM_IMAGES=0` ou `=1` | desliga ou força as imagens, por cima de `[interface] images` |
| `ZAPTERM_DATA_DIR` | troca a pasta de dados |
| `ZAPTERM_CACHE_DIR` | troca a pasta de cache |
| `ZAPTERM_SOCKET` | troca o socket |
| `TERMINAL` | terminal aberto pelo clique, se o config não definir |

## Chamadas de voz (experimental)

Desligado por padrão. Para ligar:

```toml
[calls]
answer = true
```

e `zapterm restart`. **Use fone:** não há cancelamento de eco. Entram o
microfone e a saída padrão do PipeWire ou PulseAudio, pelo GStreamer.

**Para ligar**, abra a conversa da pessoa e clique no botão `ligar` no
cabeçalho (ou `alt+t`). O botão vira `confirmar?`: um segundo clique, em
até 5 segundos, faz a ligação. Sem ninguém atender em 1 minuto, ela é
cancelada. Não há som de "chamando"; a barra de baixo mostra o andamento.

Com uma chamada tocando, a barra de baixo mostra quem liga, de qualquer
tela:

| Atalho | O que faz |
|---|---|
| `alt+l` | atende |
| `alt+b` | recusa a que está tocando, cancela a que você fez, ou desliga |
| `alt+u` | liga e desliga o mudo |

- Só chamadas de voz de uma pessoa, uma de cada vez. Vídeo e grupo
  continuam no celular.
- É preciso um zapterm aberto. A ligação desliga se o zapterm que a fez ou
  atendeu fechar, se o daemon sair, ou depois de 2 minutos sem nenhum áudio
  do outro lado.
- O microfone só abre depois que a ligação é atendida, por você ou pela
  outra pessoa.
- Com a opção ligada, o computador avisa quem liga de que pode atender, em
  toda chamada de voz que chega, mesmo que você não atenda.
- Usa uma cópia da [meowcaller](third_party/meowcaller/VENDOR.md), que
  depende de partes internas do WhatsApp e pode parar de funcionar.

## Comandos

| Comando | Faz |
|---|---|
| `zapterm` | abre a TUI (sobe o daemon se preciso; sem sessão, mostra o login) |
| `zapterm login` | pareia por QR code e fica rodando como daemon |
| `zapterm login --telefone 5584…` | pareia pelo código de 8 letras |
| `zapterm daemon` | daemon em segundo plano (sem sessão, espera o login pela TUI) |
| `zapterm open` | traz a TUI para frente, ou abre uma |
| `zapterm launch` | abre o zapterm numa janela de terminal (o atalho do menu usa) |
| `zapterm stop` | encerra o daemon (as conversas ficam; a conexão cai) |
| `zapterm restart` | reinicia o daemon (depois de mudar `[privacy]` ou atualizar) |
| `zapterm unread [--json]` | não lidas (para barras) |
| `zapterm config` | cria o config comentado e mostra o caminho |
| `zapterm doctor` | confere o que o sistema tem e o que falta |
| `zapterm version` | versão, commit e data (também `--version` e `-v`) |
| `zapterm demo` | a TUI com conversas inventadas |
| `zapterm demo --login` | o mesmo, começando na tela de login |
| `zapterm help` | a ajuda dos comandos |

Para depuração:

```sh
zapterm chats              # lista os chats
zapterm msgs <jid> [n]     # últimas mensagens de um chat
zapterm send <jid> <texto> # envia texto
zapterm tail               # eventos ao vivo
zapterm media <jid> <id>   # baixa a mídia de uma mensagem
```

## Problemas comuns

- **Algo não funciona:** rode `zapterm doctor`. O log do daemon fica em
  `~/.local/share/zapterm/daemon.log`.
- **Sem notificação com a TUI fechada:**
  [suba o daemon com a sessão](#subir-o-daemon-com-a-sessão).
- **Fotos viram texto:** use o kitty e confira `[interface] images` e
  `ZAPTERM_IMAGES`.
- **Ícones viram quadrados:** instale uma Nerd Font ou use
  `ZAPTERM_NERDFONT=0`.
- **"o zapterm foi atualizado: feche e abra de novo":** faça isso.
  `zapterm restart` troca o daemon.
- **O celular desconectou o zapterm:** a tela de login avisa. Pareie de novo.

## Limitações

- Sem a opção acima, o zapterm não liga nem atende chamadas de voz e vídeo
  (atenda no celular); dá para recusar (`ctrl+o` na linha ou "Recusar" na
  notificação) e a conversa mostra se foi atendida, recusada ou perdida.
- Curtir ou reagir a um status fica de fora: a reação poderia ir para a sua
  lista toda de contatos.
- Mídia antiga, do histórico do pareamento, pode vir sem o necessário para
  baixar. `ctrl+o` na mensagem ou a central de mídia pedem ao celular, que
  precisa estar online.
- Figurinhas favoritas antigas costumam ter expirado no servidor do
  WhatsApp (o celular guarda cópia local); só as que ainda existem lá, ou
  que passaram por uma conversa, aparecem.
- Em grupo, o tracinho azul aparece quando pelo menos uma pessoa leu.

## Licença

[GPL-3.0](LICENSE). Usa o [whatsmeow](https://github.com/tulir/whatsmeow)
(MPL-2.0) e o [Bubble Tea](https://github.com/charmbracelet/bubbletea)
(MIT).

Em [third_party/meowcaller](third_party/meowcaller/VENDOR.md) há uma cópia da
[meowcaller](https://github.com/purpshell/meowcaller), © Rajeh Taher, sob a
[licença MIT](third_party/meowcaller/LICENSE).

Os nomes dos emojis (`internal/tui/emoji.tsv`) vêm do
[CLDR](https://cldr.unicode.org/) e da lista `emoji-test.txt` do Unicode,
© Unicode, Inc., sob a [Licença Unicode v3](https://www.unicode.org/license.txt).
