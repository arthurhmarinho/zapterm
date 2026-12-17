#!/bin/sh
# Testa o install.sh contra releases falsos, servidos em 127.0.0.1 (via
# ZAPTERM_BASE). Tudo fica num diretório temporário: não toca no seu HOME.
#
#   sh scripts/test-install.sh
set -eu

raiz=$(cd "$(dirname "$0")/.." && pwd)
S=$(mktemp -d)
servidor=""
limpa() {
	[ -z "$servidor" ] || kill "$servidor" 2>/dev/null || true
	rm -rf "$S"
}
trap limpa EXIT
trap 'exit 1' INT TERM

aborta() {
	printf 'test-install: %s\n' "$*" >&2
	exit 1
}

# O install.sh reiniciaria um daemon que achasse neste caminho.
[ ! -S "/tmp/zapterm-$(id -u).sock" ] || aborta "há um daemon em /tmp; pare-o antes de testar"

# Compila antes de isolar o HOME, para usar o cache do Go de sempre.
mkdir -p "$S/antigo" "$S/novo"
(cd "$raiz" && CGO_ENABLED=0 go build -trimpath -o "$S/antigo/zapterm" ./cmd/zapterm)
cp "$raiz/LICENSE" "$raiz/README.md" "$S/antigo/"
cp "$S/antigo/zapterm" "$raiz/LICENSE" "$raiz/README.md" "$S/novo/"
cp "$raiz/packaging/zapterm.desktop" "$raiz/packaging/zapterm.svg" "$S/novo/"

case "$(uname -m)" in
aarch64 | arm64) arch=arm64 ;;
*) arch=amd64 ;;
esac

# release <cenário> <tag> <pasta com os arquivos>
release() {
	dir="$S/releases/$1/$2"
	arquivo="zapterm_${2#v}_linux_${arch}.tar.gz"
	mkdir -p "$dir"
	# shellcheck disable=SC2046 # os nomes não têm espaço
	tar -czf "$dir/$arquivo" -C "$3" $(ls "$3")
	(cd "$dir" && sha256sum "$arquivo" >checksums.txt)
	printf '%s' "$2" >"$S/releases/$1/latest"
}
release antigo v0.1.1 "$S/antigo"
release novo v1.0.0 "$S/novo"
release adulterado v1.0.0 "$S/novo"
printf '%064d  zapterm_1.0.0_linux_%s.tar.gz\n' 0 "$arch" >"$S/releases/adulterado/v1.0.0/checksums.txt"

cat >"$S/servidor.py" <<'PY'
import http.server, os, sys

raiz, porta = sys.argv[1], sys.argv[2]


class Releases(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        p = self.path.strip("/").split("/")
        if len(p) == 3 and p[1:] == ["releases", "latest"]:
            with open(os.path.join(raiz, p[0], "latest")) as f:
                tag = f.read()
            self.send_response(302)
            self.send_header("Location", "/%s/releases/tag/%s" % (p[0], tag))
            self.end_headers()
            return
        corpo = None
        if len(p) == 4 and p[1:3] == ["releases", "tag"]:
            corpo = b"ok"
        elif len(p) == 5 and p[1:3] == ["releases", "download"]:
            caminho = os.path.join(raiz, p[0], p[3], p[4])
            if os.path.isfile(caminho):
                with open(caminho, "rb") as f:
                    corpo = f.read()
        if corpo is None:
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Length", str(len(corpo)))
        self.end_headers()
        self.wfile.write(corpo)

    def log_message(self, *args):
        pass


s = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Releases)
with open(porta + ".tmp", "w") as f:
    f.write(str(s.server_address[1]))
os.rename(porta + ".tmp", porta)
s.serve_forever()
PY
python3 -I "$S/servidor.py" "$S/releases" "$S/porta" &
servidor=$!
i=0
while [ ! -f "$S/porta" ]; do
	i=$((i + 1))
	[ "$i" -lt 100 ] || aborta "o servidor de teste não subiu"
	sleep 0.1
done
url="http://127.0.0.1:$(cat "$S/porta")"

unset ZAPTERM_BIN ZAPTERM_VERSION
export no_proxy=127.0.0.1

falhas=0
falha() {
	printf 'FALHOU [%s, %s]: %s\n' "$sh" "$caso" "$*" >&2
	falhas=$((falhas + 1))
}

# ambiente <nome>: HOME e diretórios XDG novos, dentro de S.
ambiente() {
	E="$S/env-$sh/$1"
	export HOME="$E/home" XDG_RUNTIME_DIR="$E/run" XDG_DATA_HOME="$E/data"
	export XDG_CACHE_HOME="$E/cache" XDG_CONFIG_HOME="$E/config"
	export ZAPTERM_SOCKET="$E/run/zapterm.sock"
	mkdir -p "$HOME" "$XDG_RUNTIME_DIR" "$XDG_DATA_HOME" "$XDG_CACHE_HOME" "$XDG_CONFIG_HOME"
	case "$XDG_DATA_HOME" in
	"$S"/*) ;;
	*) aborta "XDG_DATA_HOME fora do diretório de teste: $XDG_DATA_HOME" ;;
	esac
	bin="$HOME/.local/bin"
	desktop="$XDG_DATA_HOME/applications/zapterm.desktop"
	svg="$XDG_DATA_HOME/icons/hicolor/scalable/apps/zapterm.svg"
}

# instala <cenário> [VAR=valor...]: deixa a saída em $saida e o código em $rc.
instala() {
	cenario=$1
	shift
	rc=0
	saida=$(env ZAPTERM_BASE="$url/$cenario" "$@" "$sh" "$raiz/install.sh" 2>&1) || rc=$?
}

sucesso() { [ "$rc" -eq 0 ] || falha "exit $rc: $saida"; }
erro() { [ "$rc" -ne 0 ] || falha "deveria ter saído com erro: $saida"; }
binario() { [ -x "$1/zapterm" ] || falha "binário não instalado em $1"; }
sem_atalho() {
	[ ! -e "$desktop" ] || falha ".desktop criado"
	[ ! -e "$svg" ] || falha "svg criado"
}

# atalho_certo <pasta do binário>
atalho_certo() {
	if [ ! -f "$desktop" ]; then
		falha ".desktop não criado: $saida"
		return 0
	fi
	for linha in "Exec=\"$1/zapterm\" launch" "TryExec=$1/zapterm" StartupWMClass=zapterm Icon=zapterm; do
		grep -qxF -- "$linha" "$desktop" || falha "falta a linha '$linha' no .desktop"
	done
	cmp -s "$svg" "$raiz/packaging/zapterm.svg" || falha "svg diferente de packaging/zapterm.svg"
	if command -v desktop-file-validate >/dev/null 2>&1; then
		desktop-file-validate "$desktop" || falha "desktop-file-validate reprovou"
	fi
	[ -z "$(find "$E" -name '.zapterm*.new.*')" ] || falha "sobrou arquivo temporário"
}

roda_casos() {
	caso="tarball antigo"
	ambiente antigo
	instala antigo
	sucesso
	binario "$bin"
	sem_atalho

	caso="tarball novo"
	ambiente novo
	instala novo
	sucesso
	binario "$bin"
	atalho_certo "$bin"

	caso="atualização"
	cp "$desktop" "$E/antes.desktop" 2>/dev/null || true
	instala novo
	sucesso
	atalho_certo "$bin"
	cmp -s "$desktop" "$E/antes.desktop" || falha ".desktop mudou ao atualizar"

	caso="caminho com espaço"
	ambiente espaco
	pasta="$E/minha pasta/bin"
	instala novo ZAPTERM_BIN="$pasta"
	sucesso
	binario "$pasta"
	atalho_certo "$pasta"

	caso="caminho com cifrão"
	ambiente cifrao
	pasta="$E/ruim\$pasta/bin"
	instala novo ZAPTERM_BIN="$pasta"
	sucesso
	binario "$pasta"
	sem_atalho
	case "$saida" in
	*"atalho do menu não instalado"*) ;;
	*) falha "sem aviso na saída: $saida" ;;
	esac

	caso="checksum adulterado"
	ambiente adulterado
	instala adulterado
	erro
	[ ! -e "$bin/zapterm" ] || falha "binário instalado"
	sem_atalho

	caso="versão que não existe"
	ambiente inexistente
	instala novo ZAPTERM_VERSION=v9.9.9
	erro
}

for sh in sh dash; do
	command -v "$sh" >/dev/null 2>&1 || continue
	roda_casos
	printf 'casos rodados com %s\n' "$sh"
done

[ "$falhas" -eq 0 ] || aborta "$falhas falha(s)"
echo "test-install: tudo certo"
