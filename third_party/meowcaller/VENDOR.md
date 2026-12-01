# meowcaller (cópia local)

Pilha de chamadas de voz do WhatsApp em Go puro. Licença MIT (arquivo
[LICENSE](LICENSE), © Rajeh Taher). O resto do zapterm é GPL-3.0.

## Origem

- Upstream: <https://github.com/purpshell/meowcaller>
- Copiado de: <https://github.com/Kiware-co/meowcaller> (fork do upstream), no
  commit `1ae8a1621f254504f075e7c5bc01dd9880b47144` (26/11/2026), o mesmo
  testado no protótipo de atendimento.
- Esse commit está 18 commits à frente de `purpshell/meowcaller@c48c3e2`.

## PRs do upstream incluídos pelo fork

Estavam abertos no upstream quando a cópia foi feita (01/12/2026):

| PR  | Assunto |
|-----|---------|
| #26 | liga e aloca em todos os relays oferecidos (quem liga do celular ficava sem ouvir) |
| #42 | escolhe o relay de menor RTT em ofertas sem `is_fna` |
| #43 | começa a receber a mídia já na oferta (atender tarde não perde o áudio) |
| #46 | filtro de ofertas (`WithOfferGate`) e `HookError` exportado |
| #47 | recusa vinda de outro aparelho da conta não encerra a chamada recebida |
| #50 | chamada atendida sobrevive a um erro no ack do aceite |

O fork ainda traz commits próprios depois desses merges: ajuste do caminho de
import do whatsmeow e o `Player` recortando os quadros em `FrameSamples`.

## Mudanças nossas

1. Imports reescritos para
   `github.com/arthurhmarinho/zapterm/third_party/meowcaller`. É um pacote do
   módulo do zapterm: sem `go.mod` próprio e sem `replace`.
2. Removidos: `go.mod`, `go.sum`, `examples/`, `diag/extension/`,
   `diag/extension-server/`, `scripts/`, `mlow/testdata/` (6,7 MB) e os
   arquivos de configuração do repositório (`.github/`, `.gitignore`,
   `.gitattributes`, `.editorconfig`, `.pre-commit-config.yaml`,
   `.coderabbit.yaml`, `AGENTS.md`, `CLAUDE.md`). `go.mod` do fork apontava o
   whatsmeow para `devlikeapro/whatsmeow` com um `replace`; aqui vale o
   whatsmeow do zapterm.
3. Removidas as funções de teste de `mlow/` que liam `mlow/testdata/`, os
   helpers que só elas usavam e os arquivos que ficaram sem teste. Com isso o
   codec MLow perde a maior parte da verificação contra vetores de referência:
   **ao mexer em `mlow/`, rode os testes na cópia completa do fork**.
4. `source.go`: removidos `MP3File` e `OpusFile` (e o exemplo com MP3 no
   README), para não trazer `go-mp3` e `pion/opus`.
5. Acrescentado `discard_playout_test.go`, que prova, com o
   `audioPlayoutBuffer` real, por que o zapterm põe um sink que joga fora
   (`internal/voice.Discard`) enquanto a chamada toca. Mantenha-o ao
   atualizar.
6. **Áudio retido até atender** (chamada 1:1 recebida), com testes em
   `media_hold_test.go`.

   *Motivo:* com a mídia começando já na oferta (PR #43), o servidor mandava
   `accepted_elsewhere` aos outros aparelhos 1 a 2 s depois da oferta, antes do
   `Answer`. A suspeita, **ainda não confirmada com chamada real**, é o RTP de
   silêncio do "Send loop": para o servidor, este aparelho teria atendido.

   - Até `Answer`, continuam preaccept, DTLS/SCTP, allocate em todos os relays,
     keepalive/STUN e a recepção, mas não sai nenhum RTP nem RTCP (áudio, sender
     reports, PLI, vídeo, reações). `relayFanout` recusa tudo o que não é STUN;
     cada emissor também confere antes (`mediaHold`), para não consumir o
     `Player`, números de sequência, índice SRTCP nem o keyframe pendente.
     Chamadas feitas e de grupo não mudam.
   - Sem `<mute_v2>`, o `<accept>` sai `acceptMuteTimeout` (3 s) depois do
     `Answer`, uma vez só. Encerrar antes cancela o prazo; `Reject` e `Hangup`
     esperam um accept que já esteja saindo, para não passarem à frente dele.
   - Um segundo `Answer` numa chamada 1:1 passou a ser erro.
   - Para testar sem rede: `relayFanout` usa a interface `relayLink` e
     `engine.dialRelays` troca a conexão. O `<accept>` sai por
     `transmitCallNode`, como as demais stanzas.

   *Cuidado:* o comentário do "Send loop" diz que o relay só repassa a mídia do
   outro lado depois de ver o nosso RTP. Se for assim, não chega áudio enquanto
   toca (o que `internal/voice.Discard` cobre) e a chamada só vira ativa depois
   do `Answer`. Só uma chamada real mostra.
7. O fim da chamada fecha os relays (`context.AfterFunc` em `runMedia`). O laço
   de recepção fica parado em `Recv`, que o cancelamento não interrompe: com o
   relay calado, ele e as conexões ficavam abertos depois de desligar. Teste:
   `TestEndingTheCallClosesTheRelayLinks`.

`mlow/internal/tables/tables.proto` mantém o `go_package` original, igual ao
descritor dentro do `tables.pb.go` gerado.

As versões das dependências novas (`pion/*`) são as do `go.mod` do fork,
menos a `pion/dtls/v3`: subiu de v3.1.2 para **v3.1.4** por causa da
GO-2026-6165 (panic ao ler um ServerKeyExchange ECDHE_PSK malformado,
alcançável por `relay.ConnectRelayMedia`). Em 01/12/2026, com ela, o
`govulncheck ./third_party/meowcaller/...` não aponta nada. Rode-o de novo a
cada atualização. `rs/zerolog` e o whatsmeow já eram usados pelo zapterm e não
mudaram.

## Como atualizar

1. Escolha o commit novo (upstream ou fork) e copie por cima, sem os itens do
   passo 2 acima.
2. Reescreva os imports:
   `grep -rIl '"github.com/purpshell/meowcaller' . | xargs sed -i 's#"github.com/purpshell/meowcaller\([/"]\)#"github.com/arthurhmarinho/zapterm/third_party/meowcaller\1#g'`
3. Refaça as demais mudanças da lista acima.
4. Compare o `go.mod` do commit novo com o do zapterm e ajuste as versões que a
   biblioteca exigir.
5. `go mod tidy && go vet ./... && go test ./...`. O teste
   `TestGanchoDeChamadasNoWhatsmeow` (internal/wa) é o que mostra se ela ainda
   se liga ao whatsmeow em uso; ele também deve rodar a cada atualização do
   whatsmeow.
6. Atualize este arquivo.
