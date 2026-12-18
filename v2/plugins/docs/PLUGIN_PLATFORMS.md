# Plataformas de plugin — Claude Code vs Hermes Agent

> Compara as duas plataformas de plugin e o contrato que cada uma exige. Conferido contra o
> código dos plugins (`v2/plugins/`) e o do Hermes Agent (`hermes_agent 0.18.0`).
>
> **Para que serve:** decidir o que pode ser compartilhado entre os dois plugins e o que
> **não pode**, e qual dos dois diretórios serve para cada plataforma (seção 3).

---

## 0. Conclusão executiva

1. **São duas plataformas incompatíveis em formato, em linguagem e em modelo de execução.**
   Nenhuma linha de código executável é compartilhável entre elas. O Claude Code executa um
   **processo externo** por hook; o Hermes Agent **importa Python dentro do processo do
   agente**.
2. **O que se compartilha é política, não código:** a identidade de memória
   (tenant + container), o invariante *1 sessão do agente = 1 sessão AnhurDB*, e a política
   de não-perda (fila, quarentena, arquivo lossless, falhar ALTO).
3. **`v2/plugins/hermes/` é um plugin do Claude Code** (`.claude-plugin/plugin.json` +
   `hooks/hooks.json` + binário Go) apontado para outro container. O Hermes Agent não consegue
   carregá-lo. Ver seção 3.
4. **O plugin do Hermes Agent é `v2/plugins/hermes-agent/`** (`plugin.yaml` com
   `name: anhurdb`, `__init__.py` com `register(ctx)`, `provider.py` com
   `AnhurDBMemoryProvider`).

---

## 1. Tabela comparativa

| Dimensão | **Claude Code** | **Hermes Agent** |
|---|---|---|
| Manifesto | `.claude-plugin/plugin.json` (JSON) | `plugin.yaml` na **raiz** do plugin (YAML) |
| Campos do manifesto | `name`, `description`, `version`, `author`, `homepage`, `keywords` | `name`, `version`, `description`; opcionais `author`, `requires_env`, `optional_env`, `kind`, `provides_tools`, `provides_hooks`. **Verificado no código real:** também `pip_dependencies` (ex.: `plugins/memory/retaindb/plugin.yaml`) e `manifest_version` |
| Catálogo | **Marketplace**: `<repo>/.claude-plugin/marketplace.json` lista `{name, source}` de cada plugin | **Não existe marketplace.** Instalação é `git clone` direto |
| Descoberta | Só o que está instalado: `~/.claude/plugins/cache/<marketplace>/<plugin>/<version>/` | 4 origens: bundled `<repo>/plugins/**`; user `~/.hermes/plugins/<nome>/`; project `./.hermes/plugins/<nome>/`; entry point pip `hermes_agent.plugins` |
| Descoberta de **memory provider** | n/a (não existe a categoria) | bundled `plugins/memory/<nome>/` **ou** user `~/.hermes/plugins/<nome>/` — **plano, não `plugins/memory/`** (`plugins/memory/__init__.py:_get_user_plugins_dir`) |
| Instalação | `/plugin marketplace add <src>` + `/plugin install <plugin>@<marketplace>` | `hermes plugins install <owner/repo[/subdir]>` |
| Modelo de instalação | **Snapshot**: o diretório é *copiado* para o cache na hora do install | **Worktree git vivo** em `~/.hermes/plugins/<nome>/` |
| Atualização | Bump de `version` no manifesto invalida o cache → `/plugin update` / reinstalar | `hermes plugins update <nome>` = `git pull` no diretório |
| Linguagem / runtime | Qualquer executável — hooks são **comandos de shell**. Aqui: binário Go estático | **Python**, importado no processo do agente (`importlib.util.spec_from_file_location`) |
| Ponto de entrada | `hooks/hooks.json` aponta comandos | `__init__.py` **deve** exportar `register(ctx)` (fallback: uma subclasse de `MemoryProvider` no módulo) |
| Pontos de extensão | hooks (comando), servidores MCP, skills, commands, agents | `ctx.register_tool / register_hook / register_command / register_cli_command / register_memory_provider / register_skill`; `ctx.llm.complete[_structured]`; `ctx.inject_message` |
| Eventos de ciclo de vida | Os que **este** plugin usa (verificados em `claude/hooks/hooks.json`): `SessionStart` com matcher `startup\|resume\|clear\|compact`, `UserPromptSubmit`, `Stop`, `SessionEnd`, `PreCompact`. A plataforma oferece outros | `VALID_HOOKS` (~25, `hermes_cli/plugins.py:135`) — inclui `pre/post_llm_call`, `pre/post_tool_call`, `on_session_start/end`, e ainda `on_session_finalize`, `on_session_reset`, `subagent_start/stop`, `pre_verify`, `pre_gateway_dispatch` |
| **Como a memória é ligada** | **Hooks de comando.** `SessionStart → recall` e `UserPromptSubmit → turn-recall` (o **stdout** do processo vira contexto); `Stop` e `SessionEnd → persist` (payload JSON no **stdin**) | **Um memory provider ativo**, escolhido por `memory.provider` em `~/.hermes/config.yaml`. O agente chama métodos do objeto **in-process** |
| Ativação da memória | Basta o plugin carregar: os hooks passam a existir | Duas coisas: o diretório existir **e** `memory.provider: <nome>` apontar para ele. Só **um** provider ativo por vez |
| Entrada de dados da conversa | Transcript **JSONL em disco** (`transcript_path`) + cursor por sessão | Objetos em memória: `user_content`, `assistant_content`, `messages` (lista estilo OpenAI) |
| Saída para o modelo | `stdout` dos hooks `SessionStart` e `UserPromptSubmit` | Retorno de `prefetch(query, session_id=...)` + `system_prompt_block()` |
| Isolamento de falha | Processo separado: pânico/erro do plugin não derruba a sessão | **In-process**: exceção do provider é capturada pelo `MemoryManager`, mas o custo/latência é do turno do agente |
| Onde vive o segredo | `~/.anhur-<plugin>-memory/env` (0600), **lido pelo próprio binário** | `~/.hermes/.env` / ambiente do processo; `hermes memory setup` grava secrets no `.env` a partir de `get_config_schema()` |
| Falha silenciosa característica | Plugin não carregado / hook não registrado → **nada roda**, sem erro, sem log | `is_available()` retorna `False` (ou diretório não encontrado) → `logger.debug("Memory provider '%s' not found or not available")` e a sessão segue **sem memória** (`agent/agent_init.py:1317-1320`) |

### 1.1 Equivalência de eventos (o mapa que não é 1:1)

| Intenção | Claude Code | Hermes Agent |
|---|---|---|
| Injetar memória no início | hook `SessionStart` → stdout | `initialize(session_id, **kwargs)` + `system_prompt_block()` + `prefetch()` |
| Injetar memória **a cada turno** | hook `UserPromptSubmit` → stdout | `prefetch(query)` roda **antes de cada chamada de LLM** |
| Persistir o turno | hook `Stop` → lê o delta do transcript | `sync_turn(user_content, assistant_content, *, session_id, messages)` |
| Fim de sessão | hook `SessionEnd` (não dispara em `kill -9`) | `on_session_end(messages)` + `shutdown()` |
| **Troca de session_id no meio do processo** | **não existe** — `/clear` e `/compact` abrem um novo `SessionStart` | **`on_session_switch(new_session_id, parent_session_id=, reset=, rewound=)`** — dispara em `/resume`, `/branch`, `/reset`, `/new` e na **compressão de contexto** |
| Saber que o contexto é de cron/subagente | não existe | `initialize(**kwargs)` recebe `agent_context` ∈ {`primary`, `subagent`, `cron`, `flush`} |
| Ferramentas para o modelo | servidor MCP, opcional (o plugin não registra nenhum) | `get_tool_schemas()` + `handle_tool_call()` |

> **Duas linhas dessa tabela decidem a corretude e não têm análogo no lado Claude:**
> `on_session_switch` e `agent_context`. Um provider que os ignore **mistura sessões**
> (viola o invariante inviolável) e **grava prompt de cron como se fosse conversa do
> usuário**. Nenhum código copiado do plugin do Claude tem como cobrir isso, porque no
> Claude Code esses eventos não existem.

---

## 2. Contratos reais (verificados, não lembrados)

### 2.1 Claude Code — o que o `core` Go realmente faz

`v2/plugins/core/` **não é um motor de memória neutro**. Ele é um motor de hook do
Claude Code:

| Acoplamento | Onde | Consequência |
|---|---|---|
| `hookInput{session_id, transcript_path, cwd}` | `plugins/core` | é o payload de stdin **do Claude Code** |
| Fallback `~/.claude/projects/<cwd-mungido>/<session>.jsonl` | `plugins/core` | caminho **do Claude Code** |
| Formato de linha do transcript (`type: user\|assistant`, blocos `text`/`tool_use`/`tool_result`/`thinking`) | `plugins/core` | formato **do Claude Code** |
| Cabeçalho do chunk `"Claude Code session <id> — conversation excerpt…"` | `plugins/core` | **a fila inteira depende dessa string**: `sessionFromChunk` faz o parse dela para devolver o chunk à sessão certa; sem ela o chunk vai para quarentena |
| Cursor por sessão em arquivo | `plugins/core` | pressupõe transcript em disco crescendo por append |

Ou seja: mesmo que o Hermes rodasse um binário Go, **este** binário não serviria — ele lê um
arquivo que o Hermes não escreve, num formato que o Hermes não usa.

O que é genuinamente reaproveitável é **política**, e está nas seguintes funções (leia-as
antes de escrever o equivalente Python): `Run` (guarda de chave + arquivo antes de desistir), `flushQueue` + `quarantineChunk`,
`archiveTranscript`, `formatMemory` (backlog/quarentena **acima** da
memória), e `loadEnvFileInto`.

### 2.2 Hermes Agent — o contrato do memory provider

Fonte: `~/.hermes/hermes-agent/agent/memory_provider.py`,
`plugins/memory/__init__.py`, `agent/memory_manager.py`, `agent/agent_init.py:1256-1322`.

**Obrigatórios (`@abstractmethod`)** — sem os quatro a classe nem instancia:

```python
@property
def name(self) -> str: ...
def is_available(self) -> bool: ...
def initialize(self, session_id: str, **kwargs) -> None: ...
def get_tool_schemas(self) -> list[dict]: ...
```

**Opcionais que importam para nós** (default no-op — o silêncio é o default):
`system_prompt_block()`, `prefetch(query, *, session_id)`, `queue_prefetch(...)`,
`sync_turn(user_content, assistant_content, *, session_id, messages)`,
`handle_tool_call(tool_name, args, **kwargs) -> str`, `shutdown()`,
`on_turn_start(turn_number, message, **kwargs)`, `on_session_end(messages)`,
**`on_session_switch(new_session_id, *, parent_session_id, reset, rewound, **kwargs)`**,
`on_pre_compress(messages) -> str`, `on_delegation(task, result, *, child_session_id)`,
`on_memory_write(action, target, content, metadata)`, `get_config_schema()`,
`save_config(values, hermes_home)`, `backup_paths()`.

**`initialize(**kwargs)` sempre traz** `hermes_home` e `platform`; e conforme o caso
`agent_context`, `agent_identity`, `agent_workspace`, `parent_session_id`, `user_id`,
`user_id_alt`, `user_name`, `chat_id`, `chat_name`, `chat_type`, `thread_id`,
`gateway_session_key`, `session_title`. No CLI vêm também `warning_callback` e
`status_callback` (`agent_init.py:1278-1280`) — **os únicos canais do provider que chegam ao
olho do usuário**.

#### Três armadilhas verificadas no código (nenhuma está no resumo do contrato)

1. **`ctx.register_hook` e `ctx.register_tool` são NO-OP para um memory provider.**
   Quando o provider é carregado, o loader passa um contexto falso
   (`plugins/memory/__init__.py:319-336`, classe `_ProviderCollector`) que só implementa
   `register_memory_provider`; `register_tool`, `register_hook` e `register_cli_command`
   são `pass`. Além disso o `PluginManager` **pula** plugins `kind == "exclusive"`
   (`hermes_cli/plugins.py:1353-1364`) — e um plugin com `register_memory_provider` no
   `__init__.py` é auto-coagido para `exclusive`
   (`hermes_cli/plugins.py:1548-1568`). **Portanto: um plugin de memória não ganha hooks.**
   Tudo que ele precisa fazer no ciclo de vida tem de sair dos métodos do `MemoryProvider`.
   Traduzir "hook SessionStart" para `ctx.register_hook("on_session_start", ...)` produz
   código que **nunca executa e não reclama**.
2. **`is_available() == False` desliga a memória em nível DEBUG.**
   `agent_init.py:1269-1320`: se `is_available()` for falso, o provider nem é adicionado, o
   log é `logger.debug("Memory provider '%s' not found or not available")` e a sessão segue.
   Pior: `warning_callback`/`status_callback` só são entregues em `initialize()`, que nunca
   é chamado nesse caminho. **Logo, `is_available()` que devolve `False` por falta de chave
   precisa gritar sozinho** (stderr) antes de retornar — senão a memória
   some em silêncio.
3. **O diretório do usuário é plano, e é o NOME DO DIRETÓRIO que manda.** Provider instalado
   pelo usuário vive em `~/.hermes/plugins/<dir>/`, **não** em
   `~/.hermes/plugins/memory/<dir>/` (`plugins/memory/__init__.py:_get_user_plugins_dir` +
   `_iter_provider_dirs`); `plugins/memory/<nome>/` é o caminho dos providers **bundled**
   dentro do repo do Hermes. E a chave de identidade é o **nome do diretório**:
   `_iter_provider_dirs` devolve `(child.name, child)` e `find_provider_dir(name)` resolve
   `user_dir / name` — portanto `memory.provider` tem de casar com o **diretório**, não com
   o campo `name` do manifesto. Os dois só coincidem porque `hermes plugins install` nomeia
   o diretório a partir de `manifest["name"]` (`hermes_cli/plugins_cmd.py:496-502`); numa
   cópia manual, quem decide é o `mkdir`.

**Contrato de handler de tool** (vale para `handle_tool_call`): `-> str`, **sempre** JSON
string, sucesso e erro; **nunca** levanta exceção; usa `.get()`, nunca indexação direta.

---

## 3. Por que `v2/plugins/hermes/` não serve para o Hermes Agent

`v2/plugins/hermes/` tem `.claude-plugin/plugin.json`, `hooks/hooks.json`, `cmd/…/main.go` e
binários Go em `bin/`. O nome diz *hermes*; o formato é *Claude Code*.

O Hermes Agent procura `plugin.yaml` e um `__init__.py` Python (seção 2.2). Ele não lê
`.claude-plugin/`, não interpreta `hooks.json` e não executa binários como pontos de extensão.
Um plugin nesse formato é **invisível** para ele: não dá erro, simplesmente não existe. Nenhuma
configuração, chave ou container muda isso. Use `v2/plugins/hermes-agent/`.

**Regra 1:** *um plugin só existe depois que a plataforma-alvo confirma que o carregou.* No
Claude Code isso é `claude plugin list` + o bloco chegando ao modelo; no Hermes é
`hermes memory status` mostrando o provider **available** + o `prefetch` chegando ao modelo.

**Regra 2:** *um componente que não consegue cumprir sua função tem de ser VISÍVEL, e a rede de
segurança nunca pode depender daquilo que ela protege.* Por isso o arquivo lossless é gravado
antes de qualquer `return` por chave ausente, e `is_available()` avisa antes de devolver `False`
(armadilha 2 da seção 2.2).

---

## 4. O que os dois compartilham de verdade — e o que não

### 4.1 Compartilhado (política, obrigatória nos dois)

| Política | Enunciado | Onde está no Go (referência para espelhar) |
|---|---|---|
| **Identidade de memória** | `ANHUR_API_KEY` seleciona o **tenant**; `ANHUR_CONTAINER` seleciona o **perfil de memória dentro do tenant**; `ANHUR_URL` o endpoint. Container é filtro **duro** do recall e deve ser escolhido uma vez e mantido | `newMemory` (`WithUserID`) |
| **1 sessão = 1 sessão (INVIOLÁVEL)** | Uma sessão do agente = **uma** sessão AnhurDB, com o id **da conversa**. `CreateSession` antes do primeiro `Add`. `WithSessionID` **explícito em todo write** — nunca herdar a sessão registrada no cliente | `plugins/core` |
| **Nunca adivinhar sessão** | Chunk sem sessão provável vai para **quarentena**, nunca para "a sessão atual" nem para o container. Perder disponibilidade é aceitável; perder atribuição não é | `quarantineChunk` |
| **Não-perda** | Falha de rede → fila em disco + retry em toda operação seguinte; nome de arquivo único por escrita; falha de escrita na fila **falha ALTO** | `queueChunk`, `flushQueue` |
| **A rede de segurança vem antes da desistência** | O arquivo verbatim é gravado **antes** de qualquer `return` por falta de credencial | `plugins/core` |
| **Falhar ALTO** | Nada de `exit 0` mudo. Diagnóstico no canal que o humano lê (stderr) **e** no log | `plugins/core` |
| **Registrar a FONTE da credencial, nunca o valor** | `environment \| file \| missing` | `apiKeySource` |
| **O backlog sobe para o modelo** | Backlog e quarentena aparecem **no topo** do bloco de memória, com ordem explícita de contar ao usuário — log não alcança ninguém | `formatMemory` |
| **Chave fora do transcript** | Só header `X-API-Key`. Nunca em stdout, log, transcrição ou argumento de tool | `logLine` |

### 4.2 **Não** compartilhável: por que o core Go não vai para o Hermes

1. **Modelo de execução.** O Hermes importa Python no processo do agente e chama métodos
   síncronos cujo **valor de retorno** entra no contexto (`prefetch() -> str`). Um binário Go
   só entraria por subprocess a cada turno: um `fork+exec` por chamada de LLM, serialização
   do `messages` para stdin, e o retorno teria de ser re-parseado. Troca-se uma chamada de
   função por um protocolo — sem ganho algum.
2. **O core Go não é neutro** (seção 2.1): ele lê o transcript JSONL do Claude Code, num
   caminho do Claude Code, e a recuperação da fila depende literalmente da string
   `"Claude Code session <id>"`. No Hermes não existe nem o arquivo nem o formato.
3. **Faltam conceitos inteiros.** `on_session_switch` (o session_id **muda no meio do
   processo**) e `agent_context` (`primary`/`subagent`/`cron`/`flush`) não têm análogo no
   Claude Code e não existem no core Go. São exatamente os dois pontos onde o invariante
   1-sessão-1-sessão e a integridade do que é "conversa do usuário" se quebram.
4. **Empacotamento.** O Claude Code aceita binário porque o plugin é copiado e o hook é um
   comando; o Hermes instala por `git clone` e importa Python, com dependências declaradas
   em `pip_dependencies`. Enviar binários por plataforma dentro de um plugin Python é
   arrastar o problema de distribuição do Go para dentro do `pip`.
5. **Já existe a peça certa.** O SDK Python oficial (`v2/python`) tem paridade obrigatória
   com o Go (regra dos 3 SDKs). O plugin do Hermes deve **dogfoodar o SDK Python**,
   exatamente como o plugin do Claude dogfooda o SDK Go. Reimplementar HTTP à mão no plugin
   seria criar um quarto cliente sem paridade.

**Conclusão:** o compartilhamento acontece **uma camada abaixo** — no SDK, que já é
compartilhado por contrato — e **uma camada acima** — na política, que este documento fixa.
No meio, os dois plugins são implementações independentes.

### 4.3 O que precisa ser espelhado à mão

Cada item abaixo é uma linha da seção 4.1 e deve existir nas **duas** implementações, com
teste **em cada linguagem**:

| # | Política | Go | Python |
|---|---|---|---|
| P1 | Config lida do próprio arquivo, ambiente vence arquivo, fonte registrada | `envfile.go` + `envfile_test.go` | ler `~/.anhur-hermes-memory/env` (ou o `.env` do Hermes) sem depender de shell |
| P2 | Credencial ausente → grita (stderr/`warning_callback`) e **não** some | `plugins/core` | `is_available()` grita antes de devolver `False` |
| P3 | Arquivo lossless antes de desistir | `archiveTranscript` chamado no caminho de falha | idem, a partir de `messages` |
| P4 | `CreateSession` + `WithSessionID` explícito em todo write | `plugins/core` | idem via SDK Python |
| P5 | Fila em disco + retry + nome único + falha de fila loga alto | `queueChunk`/`flushQueue` | idem |
| P6 | Quarentena para chunk sem sessão provável, nunca adivinhar | `quarantineChunk` | idem |
| P7 | Backlog/quarentena no topo do bloco injetado | `formatMemory` | topo do `prefetch()` / `system_prompt_block()` |
| P8 | Chave nunca no transcript/log | `logLine` | idem — e **cuidado extra**: no Hermes o provider roda no mesmo processo do agente |
| P9 | **`on_session_switch`** mantém 1-sessão-1-sessão em `/resume`, `/branch`, `/reset`, `/new` e compressão | **não existe (não se aplica)** | **obrigatório** |
| P10 | `agent_context != "primary"` não escreve memória do usuário | **não existe (não se aplica)** | **obrigatório** |

### 4.4 A regra de paridade dos 3 SDKs se aplica aqui?

**Sim, adaptada — e é importante entender a diferença.**

Os 3 SDKs (Go/Python/TS) têm paridade de **API**: os mesmos métodos, os mesmos parâmetros,
porque falam o mesmo protocolo. Um bugfix vai nos três no mesmo PR porque é literalmente o
mesmo bug traduzido.

Os 2 plugins **não** têm paridade de API — as plataformas são diferentes por natureza. Eles
têm paridade de **política**. Então a regra vira:

> **Regra de paridade de plugins.** Qualquer PR que altere uma das políticas P1–P10 num
> plugin **deve** alterá-la no outro no mesmo PR, **ou** declarar no corpo do PR por que a
> política não se aplica àquela plataforma (as únicas exceções conhecidas hoje são P9 e P10,
> que não existem no Claude Code). A tabela 4.3 é a fonte da verdade; um teste com o mesmo
> nome deve existir dos dois lados.

**Como a deriva será detectada (e não apenas prometida):**

1. A tabela 4.3 vive **neste arquivo**, não na cabeça de ninguém.
2. Os testes espelhados usam o mesmo nome nas duas linguagens (ex.:
   `TestMissingKeyArchivesBeforeGivingUp` / `test_missing_key_archives_before_giving_up`),
   de modo que a ausência de um lado é visível por `grep`.
3. **Nenhum dos dois plugins conta como entregue enquanto a plataforma-alvo não confirmar o
   carregamento** (seção 6).

---

## 5. Matriz de instalação (comandos reais)

### 5.1 Claude Code — `anhurdb-memory`

```
# dentro do Claude Code (slash commands)
/plugin marketplace add Yoven/AnhurDB-SDK      # ou: /plugin marketplace add /caminho/para/AnhurDB-SDK
/plugin install anhurdb-memory@anhur           # instalar em escopo USER
```

```bash
# configuração — arquivo 0600 FORA de qualquer repositório
install -m 700 -d "$HOME/.anhur-claude-memory"
umask 177
cat > "$HOME/.anhur-claude-memory/env" <<'EOF'
export ANHUR_API_KEY="anhur_…chave_do_tenant…"
export ANHUR_URL="https://db.anhur.io"
export ANHUR_CONTAINER="claude-ltm"
EOF
```

```bash
# publicar uma mudança (o bump de version é o que invalida o cache — não é burocracia)
cd v2/plugins/claude
make release-binaries
$EDITOR .claude-plugin/plugin.json     # version: X.Y.Z+1
# reinstalar pelo marketplace
```

- Um marketplace com source `directory` lê o worktree **vivo**: mover ou renomear
  `.claude-plugin/marketplace.json` impede o plugin de carregar, em silêncio.
- `make deploy` **não** é caminho de release: sobrescreve só o binário no cache e mascara o
  fato de que o cache é um snapshot.

### 5.2 Hermes Agent — `anhurdb` (fonte em `v2/plugins/hermes-agent/`)

```bash
# instalar direto do monorepo (owner/repo/subdir é aceito por _resolve_git_url)
hermes plugins install Yoven/AnhurDB-SDK/v2/plugins/hermes-agent
#   → git clone; o diretório instalado recebe o NOME do campo `name` do plugin.yaml
#   → ~/.hermes/plugins/anhurdb/   ← É ESTE NOME que vai em memory.provider

# ativar como provider de memória (só UM ativo por vez)
hermes memory setup           # walkthrough guiado por get_config_schema()
hermes memory setup anhurdb   # ativar direto
hermes memory status          # o que está ativo e se está available

# manutenção
hermes plugins list
hermes plugins update anhurdb # git pull no diretório instalado
hermes plugins remove anhurdb
hermes memory off             # volta para a memória built-in (memory.provider = "")
```

Equivalente manual (útil em dev, sem git) — **o nome do diretório é o id do provider**:

```bash
mkdir -p ~/.hermes/plugins/anhurdb
cp v2/plugins/hermes-agent/*.py v2/plugins/hermes-agent/plugin.yaml ~/.hermes/plugins/anhurdb/
$EDITOR ~/.hermes/config.yaml     # memory: { provider: anhurdb }
```

| | Claude Code | Hermes Agent |
|---|---|---|
| Origem | marketplace git/dir | git clone (ou cópia manual) |
| Destino | `~/.claude/plugins/cache/anhur/<plugin>/<version>/` | `~/.hermes/plugins/<name>/` |
| Ativação | automática ao carregar | `memory.provider: <name>` em `~/.hermes/config.yaml` |
| Efeito imediato? | **não** — hooks são registrados no **início da sessão** | **não** — provider é resolvido no init do agente; reiniciar sessão/gateway |
| Atualização | bump de `version` + reinstall | `hermes plugins update <name>` |
| Toolchain | nenhum (binários commitados) | Python + `pip_dependencies` |

---

## 6. Checklist "a memória está viva?"

> Nenhum destes checks, exceto o último de cada lista, prova que a memória chegou ao modelo.
> Log só prova que **algo** executou o binário: execução manual e execução por hook são
> indistinguíveis. Exit 0 não prova, e ausência de erro também não. **Só perguntar ao modelo prova.**

### 6.1 Claude Code

1. **O plugin carregou.**
   ```bash
   claude plugin list      # anhurdb-memory@anhur → Status ✔ enabled
   ```
   `✘ failed to load` = nenhum hook registrado = memória morta. Causa mais comum: marketplace
   `directory` pendurado.

2. **A versão instalada é a que você acha que é.**
   ```bash
   grep -A6 '"anhurdb-memory@anhur"' ~/.claude/plugins/installed_plugins.json | grep '"version"'
   grep '"version"' v2/plugins/claude/.claude-plugin/plugin.json
   ```

3. **O binário instalado contém as correções que você espera.**
   ```bash
   BIN=$(ls ~/.claude/plugins/cache/anhur/anhurdb-memory/*/bin/anhur-claude-memory-linux-amd64 | tail -1)
   grep -ac ANHUR_ENV_FILE "$BIN"              # >0 ⇒ tem a leitura do env file
   grep -ac 'MEMORY IS NOT BEING SAVED' "$BIN" # >0 ⇒ tem o fail-loud
   grep -ac quarantine "$BIN"                  # >0 ⇒ tem a quarentena
   grep -ac ANHUR_API_KEY "$BIN"               # controle: deve ser >0 sempre
   ```

4. **A chave foi resolvida — e de onde.**
   ```bash
   grep 'config: key source=' ~/.anhur-claude-memory/plugin.log | tail -3
   ```
   Ausência dessa linha em execuções recentes = binário antigo (ver item 3).
   `key source=environment` em execução de hook é sinal de alerta: significa que a
   configuração só funciona porque **aquele** shell exportou a variável.

5. **O hook realmente disparou** (o log sozinho não diz).
   ```bash
   tail -3 ~/.anhur-claude-memory/plugin.log
   # abrir uma sessão NOVA e repetir: tem de aparecer linha nova com timestamp do início da sessão
   ```

6. **Nada preso na fila nem na quarentena.**
   ```bash
   ls ~/.anhur-claude-memory/queue/*.txt 2>/dev/null | wc -l
   ls ~/.anhur-claude-memory/queue/quarantine/*.txt 2>/dev/null | wc -l   # >0 exige humano
   ls -t ~/.anhur-claude-memory/archive | head -3                          # arquivo recente?
   ```

7. **✅ O único que fecha o loop — pergunte ao modelo.**
   ```bash
   claude -p "Sem usar ferramentas: você recebeu um bloco <anhur-memory>? \
   Se sim, cite a primeira Decision. Se não, responda SEM BLOCO." </dev/null
   ```

### 6.2 Hermes Agent

1. **O plugin está no lugar certo, com o formato certo.**
   ```bash
   ls ~/.hermes/plugins/<name>/plugin.yaml ~/.hermes/plugins/<name>/__init__.py
   grep -c 'register_memory_provider\|MemoryProvider' ~/.hermes/plugins/<name>/__init__.py
   ```
   Sem `__init__.py`, ou sem uma dessas duas strings nos primeiros 8192 bytes, o loader
   **não o reconhece como memory provider** (`_is_memory_provider_dir`).

2. **Ele foi selecionado.**
   ```bash
   grep -A2 '^memory:' ~/.hermes/config.yaml      # provider: <name>
   hermes memory status                           # lista providers e marca o ativo
   ```

3. **Ele está `available`.**
   ```bash
   hermes doctor        # "<name> configured but not available" = desligado em silêncio
   hermes dump | grep memory_provider
   ```

4. **Ele ativou de fato na inicialização do agente.** O agente loga
   `Memory provider '<name>' activated` em **INFO** (`agent_init.py:1317`). A **ausência**
   dessa linha, com `memory.provider` setado, significa `is_available() == False` ou
   diretório não encontrado — e esse caminho negativo é registrado apenas em **DEBUG**
   (`agent_init.py:1319`). Rode com log em DEBUG para ver a causa.

5. **O estado próprio do plugin está saudável** (fila, quarentena, último sync, último erro).
   O plugin **deve** expor isso — por `hermes memory status` (via `get_config_schema`/CLI
   própria) ou por um arquivo de estado com carimbo de tempo. Sem isso, o item 4 é o único
   sinal, e ele é DEBUG.

6. **✅ O único que fecha o loop — pergunte ao agente.** Faça, numa sessão nova, uma pergunta
   que só o `prefetch` responde ("qual foi a última decisão que registrei sobre X?"). Se vier
   vazio, o provider não está injetando, **não importa o que os itens 1–5 digam**.

### 6.3 Regra comum

| Sinal | Prova o quê |
|---|---|
| Existe log / o arquivo cresceu | Que **algo** rodou o código. Nada além disso |
| Exit 0 / sem erro | Nada. O motor sempre sai com 0 |
| Plugin instalado / `enabled` | Que o disco está certo. Não que o código rodou |
| Provider `available` | Que a checagem de config passou. Não que a memória chegou |
| **O modelo cita a memória de volta** | **O loop está fechado** |
