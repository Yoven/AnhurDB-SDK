# Contrato de erro dos SDKs (Go · Python · TypeScript)

**Status:** implementado · **Data:** 2026-08-13 · **Revisado:** 2026-11-21 (SDKs 4.0.0 — sem ramos para servidor antigo) · **Emenda:** 2026-12-13 (varredura S7: content_integrity, cancelamento, recusas locais) · **Origem:** benchmark LongMemEval
abortado contra produção com erro de mensagem vazia e sem status

---

## O princípio

**O cliente precisa saber o suficiente para decidir; nunca o suficiente para
mapear o cluster.**

Três decisões o cliente toma a partir de um erro, e só três:

1. **Repetir agora?** (transitório)
2. **Repetir nunca?** (contrato errado — corrigir o código)
3. **Repetir com outra credencial?** (auth)

Tudo que não serve a uma dessas três decisões é ruído para o cliente e superfície
de ataque para quem observa. Endereço de líder, ID de nó, porta interna, nome de
grupo Raft, caminho de arquivo: **nunca**.

O servidor já faz a parte dele. `router/http_proxy.go:279` deliberadamente retém
o corpo do backend e devolve um 503 genérico, com o detalhe só no log —
justamente porque o corpo do backend embute o endereço interno do líder. **Este
documento é sobre o outro lado: o SDK não pode perder o que o servidor entregou.**

---

## Os três defeitos encontrados (Python; verificar equivalentes em Go/TS)

### 1. `asyncio.TimeoutError` escapa o tratamento inteiro

`connection.py` captura `except aiohttp.ClientError`. O timeout **total** do
aiohttp levanta `asyncio.TimeoutError`, que **não é** subclasse de `ClientError`
— verificado: `issubclass(asyncio.TimeoutError, aiohttp.ClientError) == False`, e
`connection.py` não menciona `TimeoutError` em nenhuma linha.

Resultado: a exceção sobe crua, com `str()` **vazio** (`repr(str(asyncio.TimeoutError())) == "''"`)
e sem `status_code`. Foi exatamente o que abortou o benchmark:

```
FATAL during search for question gpt4_7de946e7:
```

Um erro sem texto e sem status é indistinguível de um bug do próprio cliente.

### 2. `status_code` perdido no caminho GET

O mesmo caso HTTP é tratado de dois jeitos:

```python
# connection.py (agosto/2026, antes da correção) — GET
raise AnhurError(f"Server error (HTTP {response.status}): {body_text[:500]}")     # sem status_code

# connection.py (agosto/2026, antes da correção) — POST
raise AnhurError(f"Server error (HTTP {response.status}): ...",
                 status_code=response.status)                                      # com status_code
```

(Emenda 2026-12-13: as linhas `connection.py:383/:496` citadas aqui não existem mais — o
arquivo tem 276 linhas e o caminho de request mudou para `anhurdb/client/connection_request.py`;
hoje o ramo 5xx único fica em `connection_request.py:174` e passa `status_code` nos dois verbos.)

Os ramos 409, 415 e 429 do caminho GET têm o mesmo problema. Quem programa
`if err.status_code == 409` acerta em POST e erra em GET.

### 3. Não há classificação de "vale repetir"

Hoje o chamador precisa reimplementar a regra: 5xx e 429 são transitórios, 4xx
não, ausência de status significa que a requisição não saiu do cliente. Cada
integração vai errar essa regra de um jeito diferente.

---

## O contrato

Todo erro que sai do SDK carrega **quatro** campos:

| Campo | Tipo | Significado |
|---|---|---|
| `message` | string | frase legível, **sempre não-vazia** |
| `status` | int? | status HTTP; **ausente = a requisição nunca chegou ao servidor** |
| `retryable` | bool | se repetir a mesma chamada pode ter resultado diferente |
| `kind` | enum | `auth` · `invalid_request` · `not_found` · `conflict` · `rate_limited` · `unavailable` · `timeout` · `transport` · `server` |

### Regra de `retryable`

```
retryable = true   se  kind ∈ {rate_limited, unavailable, timeout, transport}
retryable = false  se  kind ∈ {auth, invalid_request, not_found, conflict}
retryable = false  se  status ∈ [400,500) e status ≠ 429
retryable = true   se  status ≥ 500
```

**`timeout` e `transport` são retryable, mas com uma ressalva que o SDK deve
documentar e não pode resolver sozinho:** numa escrita, um timeout significa
*"pode ou não ter sido gravado"*. O servidor já é explícito sobre isso
(`response.go:190`: *"the write may or may not have committed — not retried
automatically to avoid duplicates"*). O SDK **não deve** repetir escritas
automaticamente; ele expõe `retryable=true` e deixa a decisão de idempotência
com quem chama.

### Regra de `message`

(Emenda 2026-12-13: a regra antiga pedia textos exatos — `request timed out after {N}s …`,
`could not reach AnhurDB: {Class}` — que nenhum dos três SDKs seguia. Ela agora descreve o
que os três DEVEM fazer; o desvio de cada um está listado logo abaixo.)

Nunca vazia. Quando a origem não fornece texto (o caso do `TimeoutError`), o SDK
sintetiza a partir do `kind`. O que a mensagem **deve** dizer, por caso:

| Caso | A mensagem deve conter | Pode conter |
|---|---|---|
| timeout (prazo do chamador ou timeout do cliente) | `timed out` **e** `(the server may still have processed it)` | a operação (`POST /api/v1/search`), a duração |
| transport (não alcançou o servidor, conexão caiu no meio do corpo) | que o AnhurDB não foi alcançado (`could not reach AnhurDB` / `Failed to connect to AnhurDB`) | a operação, o nome da classe da exceção |
| cancelamento pelo chamador (onde existir) | `request cancelled by the caller` — **nunca** `timed out` | a operação |

O nome da classe da exceção é aceitável; **URL, host e porta não são** — a regra
de segurança continua valendo (Python: `connection_request.py:215`; Go: `newTransportError`
em `client/transport_error.go`; TS: `clientFetch.ts`).

Conformidade em 2026-12-13 (verificado no código):

- **Go** — conforme: `<op>: request timed out (the server may still have processed it)`,
  `<op>: could not reach AnhurDB`, `<op>: request cancelled by the caller`.
- **Python** — conforme no request comum (`connection_request.py:211`, `:218`) e no upload
  (`connection_multipart.py:158`, `:163`).
- **TypeScript** — **não conforme** no timeout: `Failed to connect to AnhurDB: request timeout (30s)`
  (`src/clientFetch.ts:73`, `src/clientKeyTransport.ts:73`) não diz que o servidor pode ter
  processado, e "failed to connect" é falso para uma escrita que chegou ao servidor
  (achado F18 da varredura S7; fora deste lote).

---

## Paridade nos três SDKs

Mesmos nomes de campo, mesma enum, mesma regra de `retryable`. A nomenclatura
segue a convenção de cada linguagem, a semântica não muda.

(Emenda 2026-11-22: os blocos abaixo eram a proposta de 2026-08-13 — um
`AnhurError` struct em Go e um campo `status` em TS que nunca existiram. Agora
mostram a forma real do código.)

**Python** (`anhurdb/client/exceptions.py`)
```python
class AnhurError(Exception):
    message: str
    status_code: Optional[int]   # None = não chegou ao servidor
    kind: str                    # derivado do status quando não é passado
    retryable: bool              # derivado do kind
```

**Go** (`client/errors.go`) — não há um struct único; cada erro expõe os mesmos três métodos
```go
type ErrorKind string            // KindAuth, KindInvalidRequest, …, KindServer
type APIError struct {           // resposta HTTP não-2xx (ou recusa local, StatusCode 400)
    StatusCode int
    Body       string
}
func (e *APIError) Kind() ErrorKind
func (e *APIError) Retryable() bool
type TransportError struct{ Op string } // sem resposta HTTP; StatusCode() == 0
// Kind() é KindTransport ou KindTimeout; desde 4.1.0 KindTransport casa com
// errors.Is(err, ErrConnectionFail) e a causa continua alcançável.
```

**TypeScript** (`src/errors.ts`)
```ts
class AnhurError extends Error {
  readonly statusCode?: number      // undefined = não chegou ao servidor
  readonly kind: AnhurErrorKind
  readonly retryable: boolean
}
```

### Onde cada um precisa ser corrigido

| SDK | Ação |
|---|---|
| Python | capturar `asyncio.TimeoutError` **antes** de `aiohttp.ClientError`; passar `status_code` nos 4 ramos do caminho GET; derivar `kind`/`retryable` num único ponto |
| Go | auditar se `context.DeadlineExceeded` é embrulhado ou vaza cru — é o análogo exato do defeito nº 1 |
| TypeScript | auditar `AbortError` do `fetch` (timeout) e rejeições sem `.message`; erro de rede em `fetch` também chega sem status |

**A auditoria de Go e TS é obrigatória, não opcional.** O defeito do Python é
estrutural — "a exceção de timeout não é da família que eu capturo" — e as três
linguagens têm exatamente essa forma de armadilha.

---

## Recusa tipada: limite de records por sessão (2026-11-20, ADR-0033)

Um 409 **não** é como os outros. "A sessão está cheia" é uma recusa que nunca
melhora repetindo na mesma sessão, e um cliente que só vê `HTTP 409` não a
distingue de um conflito qualquer — foi assim que uma sessão cheia passou 10 dias
parecendo queda no plugin de memória. Os três SDKs agora levantam um erro
**tipado**, subclasse do erro de 409 que já existia (nenhum `catch` antigo quebra):

| SDK | Tipo | Campos |
|---|---|---|
| Go | `*client.SessionRecordLimitError` + sentinela `client.ErrSessionRecordLimit` | `SessionUUID string`, `Limit int`, `Count int`, `ServerMessage string`; `Kind()=conflict`, `Retryable()=false`, `StatusCode()=409`; `Unwrap()` devolve a sentinela **e** o `*APIError` 409 |
| Python | `AnhurSessionRecordLimitError(AnhurQueryError)` | `session_uuid: str`, `limit: int`, `count: int`, `server_message`, `code`; `kind="conflict"`, `retryable=False`, `status_code=409` |
| TypeScript | `AnhurSessionRecordLimitError extends AnhurError` | `sessionUuid: string`, `limit: number`, `count: number`, `serverMessage`, `code`; `kind="conflict"`, `retryable=false`, `statusCode=409` |

**Reconhecimento (4.0.0 — só pelo `code`):** o servidor sempre manda HTTP 409
`{"error": "session has reached the maximum of N records", "code": "session_record_limit", "limit": N, "count": M, "session_uuid": "..."}`
(`server/handler/service_bridge.go:109-125`, nenhum campo omitempty; único produtor
`server/service/record_session_cap.go:178`). O erro tipado exige os quatro: `code`
igual, `limit` e `count` inteiros, `session_uuid` string. Corpo com o `code` mas
com campo ausente, nulo ou de outro tipo **não** é tipado — continua o 409 genérico,
cuja mensagem cita o corpo cru; o SDK nunca inventa um `0` (Go decodifica em
ponteiros para detectar presença). O casamento pela frase e o "maximum of N records"
relido do texto (servidores anteriores a ADR-0033) foram **removidos** em 4.0.0.

**Mensagem, idêntica byte a byte nos três:**
`Conflict (HTTP 409): <error do servidor, primeiros 500 caracteres> (session record limit: session=<uuid>, limit=N, count=M)`
(em Go só este erro mudou de formato; os demais `*APIError` mantêm `AnhurDB API error (HTTP N): <corpo>`).

**gRPC:** o contrato do servidor é `codes.ResourceExhausted` + `google.rpc.ErrorInfo`
(reason `SESSION_RECORD_LIMIT`, domain `anhurdb`, metadata `session_uuid`/`limit`/`count`),
**Nenhum dos três SDKs tem transporte gRPC hoje** (todos falam REST), então não há
caminho gRPC a classificar; um transporte gRPC futuro ramifica no `reason`.

**Não-retryable não é "descarte".** Repetir na mesma sessão dá a mesma recusa até o
teto mudar no servidor. Quem não pode perder a escrita guarda e tenta DEPOIS; gravar
em outra sessão para driblar o teto fundiria conversas (no plugin de memória:
1 sessão Claude = 1 sessão AnhurDB, inviolável).

---

## Recusas tipadas da biblioteca L2 (2026-11-20, ADR-0029)

Servidor AnhurDB `fix/l2-lib-scope`. Três respostas novas, reconhecidas no
transporte dos três SDKs **depois** do teste de limite de sessão (que continua
casando só pelo próprio `code` — as duas recusas 409 nunca se confundem):

| Resposta do servidor | Go | Python | TypeScript | kind / retryable |
|---|---|---|---|---|
| Colisão: HTTP **409** `{"error":"<frase>","code":"tenant_library_collision"}` em **todas** as portas — busca, by-id, delete-by-file **e upload** (servidor 4574c4d, `handler/search_scope_request.go` `writeScopeLegError`). Os SDKs ramificam **só no `code`** (4.0.0 removeu o casamento pela frase e o ramo do upload-**400**, ambos para servidores anteriores a 4574c4d); 409 sem esse `code` é o conflito genérico | `*TenantLibraryCollisionError` + `ErrTenantLibraryCollision` (const `TenantLibraryCollisionCode`) | `AnhurTenantLibraryCollisionError(AnhurQueryError)` | `AnhurTenantLibraryCollisionError` | conflict / **false** |
| Upload status ambíguo: 409 `"record N is a file upload in more than one plane; ..."` (`handler/upload_status_scope.go:186-191`) | `*UploadStatusAmbiguousError` + `ErrUploadStatusAmbiguous` | `AnhurUploadStatusAmbiguousError` | `AnhurUploadStatusAmbiguousError` | conflict / false |
| Delete-by-file parcial: 500 `{"error","partial":true,"legs":[...]}` (`handler/record_delete_file_library.go:53-57`) | `*LibraryDeletePartialError` (`.Legs`) + `ErrLibraryDeletePartial` | `AnhurLibraryDeletePartialError` (`.legs`) | `AnhurLibraryDeletePartialError` (`.legs`) | server / **true** (o delete é idempotente; repetir é a recuperação documentada) |

Os três desembrulham/estendem o erro HTTP que já existia (Go: `errors.As(err,
&apiErr)` acha o `*APIError`; Python/TS: subclasse de `AnhurQueryError`/`AnhurError`),
então nenhum `catch` antigo quebra. As pernas do delete parcial são lidas do corpo
INTEIRO (TS passou a ler até 64 KiB do corpo de erro; a mensagem continua citando
500 caracteres), porque a frase do servidor sozinha pode passar de 500.

`ErrTenantRegistryUnavailable` (o servidor não conseguiu ler `api_keys` para provar
que não há colisão) chega como 503 em todas as portas — **inclusive o upload**, que
antes respondia 400 — e continua o erro comum `unavailable` / retryable; não é tipado.

gRPC (nenhum SDK tem transporte gRPC hoje): a colisão é `FAILED_PRECONDITION` com
`ErrorInfo{reason: "TENANT_LIBRARY_COLLISION", domain: "anhurdb"}` — o mesmo formato
do limite de sessão. Um transporte gRPC futuro deve ramificar no `reason`.

## Resposta 2xx fora do envelope (4.0.0)

Oito rotas de listagem sempre respondem um objeto JSON com uma chave de lista
(`sessions` / `records` / `entities`; tabela de rotas em `PARITY_SPEC.md`, seção
"Envelope rule"). Corpo que não é esse objeto — array cru, corpo vazio, chave
ausente, valor que não é lista nem `null` — levanta, nos três SDKs:

| Go | Python | TypeScript | kind / retryable |
|---|---|---|---|
| `*UnexpectedResponseError` (`.Route`, `.Key`) + `ErrUnexpectedResponse` | `AnhurUnexpectedResponseError(AnhurError)` (`.route`, `.key`) | `AnhurUnexpectedResponseError extends AnhurError` (`.route`, `.key`) | server / true, sem status |

Mensagem idêntica: `unexpected response from GET <rota-modelo>: expected a JSON object with "<chave>"`
(rota-modelo, ex. `/api/v1/chats/{uuid}`, nunca o caminho concreto). Antes de 4.0.0
vários desses formatos viravam "zero linhas" em silêncio. `"<chave>": null` continua
sendo lista vazia — é a resposta do servidor para zero linhas.

`GET /api/v1/profile` (sempre montada, `server/router.go (the `/profile` route)`): um 404 agora é o erro
`not_found` comum nos três — o fallback "OSS, perfil vazio" foi removido.

## Recusa local: tenant id inválido (2026-11-20, fix/sdk-audit-gaps)

`X-Tenant-ID` fora da regra do servidor (`[A-Za-z0-9_-]`, até 133 — nome composto `<clientID>_<tenantID>[_lib]`, vazio = não
configurado) é recusado ANTES de qualquer request, com o erro de validação de cada
SDK — invalid_request / **não** retryable:

| Go | Python | TypeScript |
|---|---|---|
| `*APIError` (clientSide, 400) na PRIMEIRA chamada — `NewMemory` não devolve erro | `AnhurQueryError` na construção (`HTTPConnection`/`Memory`); era `ValueError` só para CRLF | `AnhurQueryError` na construção (`new Memory`); era `Error` só para CRLF |

Mensagens byte-idênticas nos três (`INVALID_PARAM: tenant_id contains an invalid
character — allowed: letters, digits, '-' and '_'` / `INVALID_PARAM: tenant_id
exceeds 133 characters (got N)`). Antes, Go descartava o header em silêncio e o
servidor (chave mestra) caía no tenant `default` — outro store, sem erro.

## Alinhamentos de 2026-11-21 (auditoria de paridade, linhas 18-21)

| Caso | Go | Python | TypeScript | kind / retryable |
|---|---|---|---|---|
| HTTP 404 | `*NotFoundError{Status, Path}`; `errors.Is(err, ErrNotFound)` continua verdadeiro (era o sentinela nu, sem status nem caminho) | `AnhurQueryError(status_code=404)` | `AnhurQueryError` (`statusCode === 404`) | not_found / false |
| `upload` com modo desconhecido (após trim + minúsculas) | `*APIError` clientSide 400 (era `fmt.Errorf`) | `AnhurQueryError(400)` (era `ValueError`) | `AnhurQueryError(400)` (antes o modo era enviado sem normalizar e um valor desconhecido era descartado em silêncio) | invalid_request / false |
| delete-by-file sem sessão (fora de `tenant_shared`) ou sem prefixo | `*APIError` clientSide 400 (era `fmt.Errorf`) | `AnhurQueryError(400)` (era `ValueError`) | `AnhurQueryError(400)` (era `Error`) | invalid_request / false |

Mensagens: 404 = `Resource not found (HTTP 404): <caminho da API, sem base URL nem query>`,
idêntica nos três. Modo = `INVALID_PARAM: upload: mode '<valor como recebido>' is not an
upload mode (want chat|tenant_shared|client_shared)`, idêntica nos três. Delete =
`INVALID_PARAM: <método>: <argumento> is required` com o nome de cada SDK
(`DeleteFile`/`sessionUUID`, `delete_file`/`session_uuid`, `deleteFile`/`sessionUuid`),
como a recusa de escopo do mesmo método. As duas recusas L2 409 (colisão, upload
ambíguo) citam no máximo 500 caracteres da frase do servidor na mensagem — Go passou a
cortar também; o campo `ServerMessage`/`server_message` continua com a frase inteira.

## Recusa local: argumento `sessions` inválido (4.1.0, 2026-11-22)

`sessions` ausente, vazio, com entrada vazia, `"*"` misturado com uuids, ou
acima de 1000 uuids (ADR-0014) é recusado ANTES da requisição, mensagem
`INVALID_PARAM: 'sessions' ...` idêntica nos três:

| Go | Python | TypeScript | kind / retryable |
|---|---|---|---|
| `*APIError` clientSide 400 (inalterado) | `AnhurQueryError(400)` (era `AnhurError` sem status) | `AnhurQueryError(400)` (era `AnhurError` sem status) | invalid_request / false |

Antes de 4.1.0 Python e TypeScript classificavam esta recusa como
`transport` / **retryable** — mandavam repetir uma chamada que nunca passa. As
subclasses mantêm `except AnhurError` / `instanceof AnhurError` funcionando.

## Sem resposta HTTP em Go: `ErrConnectionFail` (4.1.0, 2026-11-22)

`client.ErrConnectionFail` era declarado e documentado no README, mas nenhum
caminho o devolvia: `errors.Is(err, client.ErrConnectionFail)` nunca era
verdadeiro. Desde 4.1.0 `*TransportError` de kind `transport` desembrulha para
o sentinela e para a causa (`Unwrap() []error`); kind `timeout` não casa (o
servidor pode ter processado). Python/TS já levantavam `AnhurConnectionError`.

## Recusa tipada: 401/403 com o motivo do servidor (2026-11-21)

Antes, todo 401/403 virava o erro de auth nu e o corpo era descartado: uma
recusa de escopo lia "chave inválida". Agora os três SDKs devolvem um tipo que
guarda `status`, `code` (= `body.error`, literal, lido qualquer que seja o
Content-Type — o middleware de auth responde `text/plain` com corpo JSON),
`detail` e `error_type`. Detalhe e tabela de códigos: `PARITY_SPEC.md`, seção
"401/403 on data routes keep the server's reason".

| | Go | Python | TypeScript |
|---|---|---|---|
| Tipo | `*AuthRefusedError` (Unwrap → `ErrUnauthorized`) | `AnhurAuthRefusedError(AnhurAuthError)` | `AnhurAuthRefusedError extends AnhurAuthError` |
| kind / retryable | auth / false | auth / false | auth / false |

Mensagem com código, idêntica nos três: `Authentication failed (HTTP <s>): <code>[: <detail>]`.
Corpo sem código: a mensagem histórica de cada SDK, `code` vazio.

## Emenda 2026-12-13 — integridade de conteúdo, cancelamento, recusas locais (varredura S7)

### `content_integrity`: a única 5xx permanente (F01)

O servidor responde HTTP **500** `{"error":"content_integrity","detail":"content failed integrity verification"}`
(`server/handler/service_bridge.go` → `writeErrorCode`) quando os bytes guardados de um record
falham a decifração autenticada (tag AES-GCM). A chave do código é **`error`**, não `code`.
A autenticação GCM é determinística: os mesmos bytes falham do mesmo jeito em toda leitura, então
repetir nunca resolve. **Exceção à regra "status ≥ 500 → retryable":**

```
retryable = false  se  status == 500 e body.error == "content_integrity"
```

| Go | Python | TypeScript | kind / retryable / status / code |
|---|---|---|---|
| `*APIError` com `Code == client.ContentIntegrityCode`; `errors.Is(err, client.ErrContentIntegrity)` | erro com `.code == "content_integrity"` (nome da classe: ver o código Python deste lote) | `AnhurContentIntegrityError extends AnhurError`, `.code === "content_integrity"` | server / **false** / 500 / `content_integrity` |

Um 500 sem esse `error` continua `server` / retryable. Reconhecimento só pelo código, nunca pela frase.

### Cancelamento pelo chamador não é timeout (F02)

| SDK | Cancelamento pelo chamador | Prazo / timeout |
|---|---|---|
| Go | `ctx` cancelado (`context.Canceled`) → `*TransportError`, kind **transport**, **retryable=false**, mensagem `<op>: request cancelled by the caller`, `errors.Is(err, context.Canceled)` verdadeiro, **não** casa `ErrConnectionFail`. `WaitForUpload`/`WaitForExport` embrulham o erro do `ctx` igual | `context.DeadlineExceeded` / `http.Client.Timeout` → kind **timeout**, retryable=true |
| Python | `asyncio.CancelledError` **propaga intacta** (não é `AnhurError`; nenhum `except` a engole ou embrulha) — é o mecanismo de cancelamento da linguagem | `asyncio.TimeoutError` → `AnhurConnectionError`, kind timeout, retryable |
| TypeScript | **não há API de cancelamento** (nenhum `AbortSignal` nos métodos públicos; decisão do dono, fora deste lote). Descartar a Promise **não** aborta a requisição; o que limita cada chamada é `ANHUR_REQUEST_TIMEOUT_MS` (por processo) | timeout interno → `AnhurConnectionError`, kind timeout, retryable |

Até 4.2.0 o Go classificava `context.Canceled` como `timeout` retryable ("request timed out"),
mandando quem cancelou repetir a chamada que ele mesmo interrompeu.

### Recusas locais de argumento e falhas de leitura do corpo (F03, F09)

Toda recusa feita ANTES da requisição é o erro de validação de cada SDK — Go `*APIError`
clientSide 400, Python `AnhurQueryError(status_code=400)`, TypeScript `AnhurQueryError` 400 —
kind `invalid_request`, retryable=false, mensagem `INVALID_PARAM: <método>: ...` com o nome do
método no estilo de cada linguagem. Isso inclui: sessão não aberta na escrita, texto/consulta
vazios, id ≤ 0, `score` no update, score fora de 1..10, upload de chat sem sessão/episódio, uuid
de sessão vazio, `as_of` junto de `since`/`until` na busca. Em Go `ErrEmptyAPIKey` é o mesmo valor
e agora também um `*APIError` 400; as recusas de texto vazio continuam casando
`errors.Is(err, ErrEmptyInput)`, e `*UnsupportedOptionError` expõe `Kind()`/`Retryable()`/`StatusCode()`.

Uma falha ao ler o **corpo** depois que os cabeçalhos chegaram (conexão resetada, corpo parado até
o prazo) é "sem resposta utilizável": o erro de transporte do contrato (kind `transport`, ou
`timeout` quando foi o prazo), nunca uma exceção crua — Go `*TransportError`, TypeScript
`AnhurConnectionError` (kind `timeout` para corpo parado, `transport` para reset). Em TypeScript um
corpo acima de 100 MB é kind `server`.

Nomes por SDK das recusas locais: Go `newValidationError` (`*APIError` clientSide 400); TypeScript
`AnhurQueryError` 400 via o helper `invalidArgumentError` (`src/errors.ts`); Python `AnhurQueryError(400)`.
Filtros temporais da busca com a recusa local de `as_of` + `since`/`until` (400): Go
`WithAsOf`/`WithSince`/`WithUntil`; TypeScript `asOf`/`since`/`until` (strings); Python `as_of`/`since`/`until`.

### Teste de contrato compartilhado

`v2/scripts/parity/error_cases.json` é a tabela única: cada SDK alimenta cada caso (status,
cabeçalhos, corpo) no seu caminho real resposta→erro e confere kind, retryable, status e code.
Go: `client/error_contract_parity_test.go` (`TestSharedErrorContractFixture`).

## Testes que provam o contrato

Um por SDK, tabela única, sem servidor:

1. 401 → `kind=auth`, `retryable=false`, `status=401`, `message` não-vazia
2. 400 → `kind=invalid_request`, `retryable=false`
3. 409 → `kind=conflict`, `retryable=false`, **`status=409` presente** (regressão do defeito nº 2)
4. 429 → `kind=rate_limited`, `retryable=true`
5. 503 → `kind=unavailable`, `retryable=true`
6. timeout → `kind=timeout`, `retryable=true`, `status` **ausente**, **`message` não-vazia** (regressão do defeito nº 1)
7. conexão recusada → `kind=transport`, `retryable=true`, `status` ausente
8. corpo de erro contendo `10.20.1.2:19090` → o endereço **não** aparece em `message`
9. 409 de sessão cheia — corpo estruturado → erro tipado de limite de sessão, `retryable=false`, mensagem idêntica nos três; corpo só-frase sem `code`, ou com `code` e campo ausente/nulo/de outro tipo → 409 genérico; um 409 qualquer continua genérico (`session_limit_test.go`, `test_session_record_limit.py`, `session_record_limit.test.ts`)
10. Recusas L2 (colisão 409 com `code` em toda porta; a frase sem `code` — em 409 ou 400 — é o erro genérico; upload 503 = unavailable comum, upload ambíguo 409, delete parcial 500 com pernas além do excerto) — tipadas, e um 409 genérico/sessão cheia continua o que era (`scope_errors_test.go`, `test_record_scope.py`, `record_scope.test.ts`)

11. 2xx fora do envelope nas oito rotas de listagem → `UnexpectedResponseError` com a mensagem idêntica; `"<chave>": null` → lista vazia (`envelope_only_test.go`, `test_envelope_rule.py`, `envelope_rule.test.ts`)
12. `profile()` com 404 → erro `not_found`, nunca perfil vazio (`profile_tag_test.go`, `test_http_mock.py`, `http_error_status.test.ts`)
13. Alinhamentos 2026-11-21: 404 com a mensagem compartilhada (e `errors.Is(err, ErrNotFound)` em Go), modo de upload desconhecido e argumentos vazios do delete-by-file como invalid_request sem request, excerto de 500 caracteres nas recusas L2 (`parity_nits_test.go`, `test_parity_nits.py` + `test_delete_file.py`, `parity_nits.test.ts` + `delete_file.test.ts`)
14. Emenda 2026-12-13: a tabela compartilhada `v2/scripts/parity/error_cases.json` (inclui o 500 `content_integrity` → server / **não** retryable / code), o cancelamento pelo chamador (Go: transport, não retryable, `context.Canceled`), as recusas locais como invalid_request 400 e a leitura de corpo interrompida como erro de transporte (Go: `error_contract_parity_test.go`, `transport_cancel_test.go`, `local_refusal_test.go`, `body_read_failure_test.go`)

O teste 8 é o que impede que "melhorar as mensagens de erro" vire vazamento de
topologia. O servidor já retém esse corpo; o SDK não pode reintroduzi-lo por
outro caminho.

---

## Por que isto importa além da ergonomia

O benchmark abortou em 190/200 e **não** produziu um número falso — mas só
porque o harness trata exceção desconhecida como fatal. Um cliente que
classificasse aquele erro vazio como transitório teria repetido, contado a
pergunta como miss, e publicado um recall deflacionado sem nenhum sinal de que
algo deu errado.

Esse é precisamente o modo de falha que o produto existe para eliminar. Um SDK
que perde o erro é uma memória que perde a escrita em silêncio, uma camada acima.
