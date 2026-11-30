package wa

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// eventosIgnorados: eventos do whatsmeow que o zapterm não trata, e por quê.
// Evento novo do whatsmeow falha o teste até entrar em onEvent ou aqui.
var eventosIgnorados = map[string]string{
	"QR":                            "o pareamento lê o QR pelo canal (GetQRChannel)",
	"RotateADVSecret":               "o whatsmeow troca o segredo sozinho",
	"PairError":                     "o canal do QR já devolve o erro do pareamento",
	"PairPasskeyRequest":            "pareamento por passkey não é oferecido",
	"PairPasskeyError":              "pareamento por passkey não é oferecido",
	"PairPasskeyConfirmation":       "pareamento por passkey não é oferecido",
	"QRScannedWithoutMultidevice":   "o canal do QR já avisa",
	"KeepAliveTimeout":              "o whatsmeow reconecta; Disconnected muda o estado",
	"KeepAliveRestored":             "idem",
	"ManualLoginReconnect":          "só com DisableLoginAutoReconnect, que não usamos",
	"ConnectFailure":                "motivo desconhecido; o whatsmeow registra no log e o estado fica offline",
	"CATRefreshError":               "só Messenger",
	"StreamError":                   "código desconhecido; o whatsmeow registra e reconecta",
	"FBMessage":                     "só Messenger e Instagram",
	"UserAbout":                     "o recado é pedido ao abrir o perfil",
	"IdentityChange":                "o whatsmeow troca as chaves; o zapterm não mostra códigos de segurança",
	"OfflineSyncPreview":            "só a previsão; OfflineSyncCompleted fecha",
	"MediaRetry":                    "a mídia antiga volta pelo histórico (OpRefetch), não por retry receipt",
	"NewsletterMilestone":           "marcos de canal seu, sem tela",
	"NewsletterLiveUpdate":          "contagem de reações e visualizações ao vivo, sem tela",
	"NotifyAccountReachoutTimelock": "limite de falar com desconhecidos; o envio já devolve o erro",
	"UnarchiveChatsSetting":         "arquivada conta sempre como silenciada",
	"LabelAssociationMessage":       "etiquetas em mensagens não são mostradas",
	"AppStateSyncComplete":          "refreshAppState avisa ao terminar",
	"AppStateSyncError":             "o whatsmeow registra e tenta de novo",
	"CallPreAccept":                 "andamento da chamada; CallAccept e CallTerminate bastam",
	"CallTransport":                 "transporte da mídia, que fica no celular",
	"CallOfferNotice":               "chamada em grupo: o celular avisa",
	"CallRelayLatency":              "transporte da mídia",
	"UnknownCallEvent":              "sem conteúdo conhecido",
	"FBCallEvent":                   "só Messenger",
}

// naoSaoEventos: structs do pacote que são pedaços de outros eventos.
var naoSaoEventos = map[string]bool{"BlocklistChange": true, "MediaRetryError": true,
	"NewsletterMessageMeta": true, "MexNotificationData": true}

func TestTodoEventoTemDestino(t *testing.T) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "go.mau.fi/whatsmeow").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	dir := filepath.Join(strings.TrimSpace(string(out)), "types", "events")
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	existem := map[string]bool{}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		tree, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, f.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range tree.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, s := range gd.Specs {
				ts := s.(*ast.TypeSpec)
				if _, ok := ts.Type.(*ast.StructType); ok && ts.Name.IsExported() && !naoSaoEventos[ts.Name.Name] {
					existem[ts.Name.Name] = true
				}
			}
		}
	}
	if len(existem) < 50 {
		t.Fatalf("achei só %d eventos em %s", len(existem), dir)
	}
	tratados := eventosTratados(t)
	for ev := range existem {
		switch _, ign := eventosIgnorados[ev]; {
		case tratados[ev] && ign:
			t.Errorf("%s: tratado e na lista de ignorados", ev)
		case !tratados[ev] && !ign:
			t.Errorf("%s: evento sem destino: trate em onEvent ou ponha em eventosIgnorados com o motivo", ev)
		}
	}
	for ev, motivo := range eventosIgnorados {
		if !existem[ev] {
			t.Errorf("%s: ignorado mas não existe mais", ev)
		}
		if len(strings.TrimSpace(motivo)) < 4 {
			t.Errorf("%s: ignorado sem motivo", ev)
		}
	}
	for ev := range tratados {
		if !existem[ev] {
			t.Errorf("%s: tratado mas não existe", ev)
		}
	}
}

// eventosTratados lê o switch de onEvent. Um case vazio não conta.
func eventosTratados(t *testing.T) map[string]bool {
	t.Helper()
	tree, err := parser.ParseFile(token.NewFileSet(), "daemon.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	ast.Inspect(tree, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "onEvent" {
			return true
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			cc, ok := n.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, e := range cc.List {
				star, ok := e.(*ast.StarExpr)
				if !ok {
					continue
				}
				if sel, ok := star.X.(*ast.SelectorExpr); ok {
					if len(cc.Body) == 0 {
						t.Errorf("%s: case vazio em onEvent", sel.Sel.Name)
						continue
					}
					out[sel.Sel.Name] = true
				}
			}
			return true
		})
		return false
	})
	return out
}
