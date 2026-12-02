package core

// deliver_session.go — fatiar o texto de uma sessão em chunks e entregar cada um,
// enfileirando o que falhar. Um domínio: "do texto já extraído até o AnhurDB (ou a
// fila), sem perder um chunk". Moveu-se de persist.go em 2026-12-02 para o
// persist.go não crescer ao ganhar os file_refs (file_refs.go). Regra do corte.

import (
	"context"
	"fmt"
	"time"

	"github.com/Yoven/AnhurDB-SDK/v2/golang/v4/client"
)

// deliverSessionText fatia o texto e entrega cada pedaço, enfileirando o que não
// passar. Devolve true quando TODOS os chunks foram aceitos pelo AnhurDB, e os ids
// dos registros episódicos que o AnhurDB criou para os chunks aceitos AGORA.
//
// Junior Tip [uma regra, duas portas, 2026-07-31]: esta função era o corpo do
// cmdPersist. Saiu de lá porque a reconciliação (reconcile.go) precisa entregar
// exatamente do mesmo jeito — mesmo fatiamento, mesmo cabeçalho, mesma política
// de retentativa, mesma fila. Uma segunda cópia do laço divergiria no primeiro
// ajuste que alguém fizesse num dos lados, e a divergência apareceria como
// memória gravada com formato diferente conforme o caminho que a trouxe.
//
// Junior Tip [por que devolver os ids em vez de anexar os file_refs aqui, 2026-12-02]:
// quem chama (cmdPersist) precisa marcar a entrega como CONFIRMADA logo depois desta
// função. Se os PATCHes dos file_refs rodassem aqui dentro, cada um (~0,3 s) alargaria
// a janela entre "o AnhurDB aceitou" e "anotamos que aceitou"; um hook morto nessa
// janela faz a reconciliação reenviar o delta inteiro — memória duplicada. Então esta
// função só ENTREGA e devolve os ids; os file_refs são anexados depois da confirmação
// (attachFileRefsToRecords). Chunk que foi para a fila não tem id aqui e fica sem refs.
func deliverSessionText(ctx context.Context, cfg config, mem *client.Memory,
	sessionID string, text string) (allDelivered bool, deliveredRecordIDs []int64) {
	// Junior Tip [no-silent-loss chunking, 2026-06-20]: a long delta is split into
	// maxChunkChars-sized pieces and EACH is persisted (queued on failure), instead of
	// truncating to the last maxChunkChars and dropping the rest. Every chunk stays a
	// search-/extraction-friendly size and nothing is lost.
	chunks := splitIntoChunks(text, cfg.maxChunkChars)
	if len(chunks) == 0 {
		return false, nil
	}
	buildChunk := func(chunkIndex int, body string) string {
		label := ""
		if len(chunks) > 1 {
			label = fmt.Sprintf(" [part %d/%d]", chunkIndex+1, len(chunks))
		}
		return fmt.Sprintf("Claude Code session %s — conversation excerpt%s (%s):\n%s",
			sessionID, label, time.Now().UTC().Format(time.RFC3339), body)
	}

	// Junior Tip [session-first 2026-07-18]: register the Claude conversation
	// uuid before any ingest. Idempotent upsert — safe to call every persist.
	sessionOutcome := deliverWithRetry(ctx, func() error {
		_, createSessionErr := mem.CreateSession(ctx, client.WithCreateSessionID(sessionID))
		return createSessionErr
	})
	if sessionOutcome.err != nil {
		logLine(cfg, fmt.Sprintf("deliver: CreateSession failed after %d attempt(s) (%s) — queueing all %d chunk(s): %v",
			sessionOutcome.attemptsMade, terminalityLabel(sessionOutcome.terminal), len(chunks), sessionOutcome.err))
		for chunkIndex, body := range chunks {
			queueChunk(cfg, buildChunk(chunkIndex, body))
		}
		return false, nil
	}

	sent, queued := 0, 0
	// sessionFullCause, once set, sends the remaining chunks of this session straight to
	// the queue: a full session refuses every one of them, and asking again per chunk
	// only spends the hook's time to log the same refusal N times.
	sessionFullCause := ""
	for chunkIndex, body := range chunks {
		chunk := buildChunk(chunkIndex, body)
		if sessionFullCause != "" {
			queueChunkWithCause(cfg, chunk, sessionFullCause)
			queued++
			continue
		}
		// Junior Tip [tenant + session, 2026-07-08]: pin the record to THIS
		// conversation's session (sessionID), NOT the container. The tenant comes
		// from the API key; each Claude Code conversation is its own session, so
		// consolidation produces one consolidated per conversation anchored at its
		// first episodic. Recall still scopes to the whole tenant.
		// Junior Tip [3 tentativas ANTES do disco, 2026-07-31]: escrever local é último
		// recurso. Um blip — eleição de líder, reconexão, 503 de deploy — não pode criar
		// uma segunda cópia da memória do usuário. Só depois de o banco não responder
		// maxDeliveryAttempts vezes (ou responder um "não" definitivo) o chunk desce para
		// a fila. Ele nunca é perdido nos dois caminhos; o que muda é quando o disco entra.
		// Junior Tip [o resultado da tentativa que DEU CERTO]: o closure roda até
		// maxDeliveryAttempts vezes e só a última execução bem-sucedida atribui
		// addResult; uma tentativa que falhou retorna antes da atribuição, então nunca
		// sobra um ID de tentativa anterior.
		var addResult *client.AddResult
		outcome := deliverWithRetry(ctx, func() error {
			attemptResult, addErr := mem.Add(ctx, chunk, client.WithSessionID(sessionID))
			if addErr != nil {
				return addErr
			}
			addResult = attemptResult
			return nil
		})
		if outcome.err != nil {
			logLine(cfg, fmt.Sprintf("deliver: chunk not delivered after %d attempt(s) (%s) — queueing: %v",
				outcome.attemptsMade, terminalityLabel(outcome.terminal), outcome.err))
			// Sessão cheia (ADR-0033): uma linha clara, e o motivo vai junto com o chunk.
			limitCause, isSessionLimit := noteSessionLimit(cfg, sessionID, outcome.err)
			if isSessionLimit {
				sessionFullCause = limitCause
			}
			queueChunkWithCause(cfg, chunk, limitCause) // fila; o próximo persist ou recall drena (sem perda silenciosa)
			queued++
		} else {
			sent++
			if addResult != nil && addResult.ID != 0 {
				deliveredRecordIDs = append(deliveredRecordIDs, addResult.ID)
			}
		}
	}
	logLine(cfg, fmt.Sprintf("deliver: session=%s chunks=%d sent=%d queued=%d", sessionID, len(chunks), sent, queued))
	return queued == 0, deliveredRecordIDs
}
