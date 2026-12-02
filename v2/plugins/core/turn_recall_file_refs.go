package core

// turn_recall_file_refs.go — o encaixe dos file_refs no recall por turno. Um domínio:
// "descobrir, para cada memória que vai ser injetada, de qual trecho de conversa ela
// nasceu, e marcar as que descrevem arquivos que mudaram desde então". A escrita das
// referências mora em file_refs.go; a comparação com o disco em file_refs_evaluate.go.
//
// Falha SEMPRE aberta: qualquer problema aqui rende um bloco sem avisos e uma linha de
// log. Este código nunca atrasa nem derruba o prompt do usuário além do orçamento.

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Yoven/AnhurDB-SDK/v2/golang/v4/client"
)

// maxFileRefParentIDs caps the episodic ids looked up in one hook run. Four candidates
// with a few dozen related ids each stay far below it; the cap only bounds a pathological
// record whose related_ids is huge.
const maxFileRefParentIDs = 200

// parseFileRefs decodes metadata.file_refs from a record's metadata JSON string. Any
// problem — empty metadata, not an object, wrong shape — yields nil: stored data is
// untrusted and a malformed ref must never turn into an error in the prompt path. The
// result is capped at maxFileRefsPerDelta: no writer of ours stores more, so more is noise.
func parseFileRefs(rawMetadata string) []fileRef {
	if rawMetadata == "" {
		return nil
	}
	var metadataObject map[string]json.RawMessage
	if json.Unmarshal([]byte(rawMetadata), &metadataObject) != nil {
		return nil
	}
	rawRefs, hasRefs := metadataObject[fileRefsMetadataKey]
	if !hasRefs {
		return nil
	}
	var refs []fileRef
	if json.Unmarshal(rawRefs, &refs) != nil {
		return nil
	}
	if len(refs) > maxFileRefsPerDelta {
		refs = refs[:maxFileRefsPerDelta]
	}
	return refs
}

// isSummaryRecordType reports the types that summarize MANY chunks.
//
// Junior Tip [consolidated/hub/router are skipped in this version]: they are born from many
// chunks of many sessions, so the union of their chunks' refs would name most of the
// repository and flag nearly every recall. A flag that fires on everything carries no
// information. Revisit only with the flag-rate numbers from the stats log line.
func isSummaryRecordType(recordType string) bool {
	return recordType == "consolidated" || recordType == "hub" || recordType == "router"
}

// annotateStaleFiles fills candidates[index].staleFiles for the records whose source chunk
// edited a file that has changed (or vanished) since. See the Junior Tips inside for why
// episodics read their own metadata and satellites go through their parent episodic.
func annotateStaleFiles(parentContext context.Context, cfg config, memory *client.Memory,
	candidates []turnCandidate, limits turnRecallLimits, workingDirectory string) {
	// Junior Tip [um lookup só, para todos os satélites]: um fact/decision/risk não carrega
	// os refs — quem os carrega é o episódico do trecho de onde ele nasceu. Como o satélite
	// aponta o pai em RelatedIDs (junto com ligações a OUTRAS sessões que não nos servem),
	// juntamos os ids de todos os satélites e fazemos UMA consulta filtrando type=episodic.
	// Uma consulta por candidato multiplicaria a latência medida (p50 0,3-0,4 s; 3 de 30
	// entre 1,2 e 1,4 s) por até 4 dentro do mesmo hook.
	parentIDs := collectSatelliteParentIDs(candidates)
	lookupLabel := "skipped"
	parentRecords := map[int]parsedParent{}
	if len(parentIDs) > 0 {
		lookupContext, cancelLookup := context.WithTimeout(parentContext, limits.fileRefLookupBudget)
		lookupStartedAt := time.Now()
		fetchedParents, lookupError := fetchParentEpisodics(lookupContext, memory, parentIDs)
		cancelLookup()
		if lookupError != nil {
			lookupLabel = "failed"
			logLine(cfg, fmt.Sprintf("turn-recall: file-refs lookup failed open after %s (budget %s): %v",
				time.Since(lookupStartedAt).Round(time.Millisecond), limits.fileRefLookupBudget, lookupError))
		} else {
			lookupLabel = time.Since(lookupStartedAt).Round(time.Millisecond).String()
			parentRecords = fetchedParents
		}
	}

	checkRun := newFileRefCheckRun(workingDirectory)
	withRefsCount, flaggedCount, unverifiableTotal := 0, 0, 0
	for candidateIndex := range candidates {
		candidate := &candidates[candidateIndex]
		refs := refsForCandidate(*candidate, parentRecords)
		if len(refs) == 0 {
			continue
		}
		withRefsCount++
		staleFiles, unverifiableCount := evaluateFileRefs(refs, checkRun)
		unverifiableTotal += unverifiableCount
		if len(staleFiles) > 0 {
			candidate.staleFiles = staleFiles
			flaggedCount++
		}
	}
	logLine(cfg, fmt.Sprintf("turn-recall: file-refs candidates=%d with_refs=%d flagged=%d unverifiable_refs=%d lookup=%s",
		len(candidates), withRefsCount, flaggedCount, unverifiableTotal, lookupLabel))
}

// parsedParent is a parent episodic reduced to what the matching needs.
type parsedParent struct {
	sessionUUID string
	refs        []fileRef
}

// collectSatelliteParentIDs unions the related ids of every satellite candidate (not
// episodic, not a summary type), deduplicated in first-seen order and capped at
// maxFileRefParentIDs.
func collectSatelliteParentIDs(candidates []turnCandidate) []interface{} {
	var parentIDs []interface{}
	parentIDSet := map[int]struct{}{}
	for _, candidate := range candidates {
		if candidate.recordType == "episodic" || isSummaryRecordType(candidate.recordType) {
			continue
		}
		for _, relatedID := range candidate.relatedIDs {
			if relatedID <= 0 || len(parentIDs) >= maxFileRefParentIDs {
				continue
			}
			if _, alreadyCollected := parentIDSet[relatedID]; alreadyCollected {
				continue
			}
			parentIDSet[relatedID] = struct{}{}
			parentIDs = append(parentIDs, relatedID)
		}
	}
	return parentIDs
}

// fetchParentEpisodics runs the ONE query for the episodics among parentIDs and parses
// their refs. Limit(len) is explicit because the server's default page is 50.
func fetchParentEpisodics(lookupContext context.Context, memory *client.Memory,
	parentIDs []interface{}) (map[int]parsedParent, error) {
	queryRequest := client.NewQuery()
	queryRequest.Filters = map[string]client.QueryOp{
		"id":   {In: parentIDs},
		"type": {Eq: "episodic"},
	}
	queryRequest.Limit(len(parentIDs))
	records, queryError := memory.Query(lookupContext, queryRequest)
	if queryError != nil {
		return nil, queryError
	}
	fetchedParents := make(map[int]parsedParent, len(records))
	for _, record := range records {
		fetchedParents[record.ID] = parsedParent{sessionUUID: record.UUID, refs: parseFileRefs(record.Metadata)}
	}
	return fetchedParents, nil
}

// refsForCandidate returns the refs that describe where this candidate came from.
//
// Junior Tip [the parent is "episodic AND same session", not just "related"]: RelatedIDs
// also holds cross-session links — other facts, episodics of OTHER conversations. Taking
// every related episodic would flag a memory because an unrelated conversation edited a
// file. The satellite's own parent is the related episodic whose session UUID equals the
// satellite's; that equality is what ties the memory to the chunk that edited the file.
func refsForCandidate(candidate turnCandidate, parentRecords map[int]parsedParent) []fileRef {
	if isSummaryRecordType(candidate.recordType) {
		return nil
	}
	if candidate.recordType == "episodic" {
		return parseFileRefs(candidate.metadata)
	}
	if candidate.sessionUUID == "" {
		return nil
	}
	var unionRefs []fileRef
	seenRefs := map[fileRef]struct{}{}
	for _, relatedID := range candidate.relatedIDs {
		parent, isParent := parentRecords[relatedID]
		if !isParent || parent.sessionUUID != candidate.sessionUUID {
			continue
		}
		for _, ref := range parent.refs {
			if _, alreadySeen := seenRefs[ref]; alreadySeen {
				continue
			}
			seenRefs[ref] = struct{}{}
			unionRefs = append(unionRefs, ref)
		}
	}
	return unionRefs
}
