package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

// A keyed token per adjacent rune pair, scoped to the archive. This is only
// a candidate filter. Equality within one archive is visible in a snapshot,
// never the words themselves. Verify the full query on the decrypted record.
// Long bodies use the scan path so capping index size never drops a match.
func (v *Vault) terms(id, text string) []string {
	pairs := map[string]bool{}
	chars := []rune(strings.ToLower(text))
	if len(chars) > 2048 {
		return []string{"scan"}
	}
	mac := hmac.New(sha256.New, v.masterKey)
	result := []string{}
	for i := 1; i < len(chars); i++ {
		part := string(chars[i-1 : i+1])
		if pairs[part] {
			continue
		}
		pairs[part] = true
		mac.Reset()
		mac.Write([]byte("alex/feishu/term/v1/" + id + "/" + part))
		result = append(result, hex.EncodeToString(mac.Sum(nil)[:16]))
	}
	return result
}

func (v *Vault) indexPersonal(ctx context.Context, tx *sql.Tx, id, key string, r PersonalRecord) error {
	terms := v.terms(id, r.Text+" "+r.Chat+" "+r.Sender+" "+r.Draft)
	data, err := json.Marshal(terms)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO personal_terms(source,object,term) SELECT ?,?,value FROM json_each(?)`, id, key, string(data))
	return err
}

// Clear the currently visible archive without changing the identity of any
// other account. A stale sync can never recreate this binding.
func (v *Vault) ForgetPersonal(ctx context.Context, s PersonalSource) error {
	tx, e := v.store.writer.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer func() { _ = tx.Rollback() }()
	ok, e := changed(tx.ExecContext(ctx, "DELETE FROM personal_sources WHERE id=? AND version=? AND locked=0", s.ID, s.Version))
	if e != nil {
		return e
	}
	if !ok {
		return ErrPersonalChanged
	}
	return tx.Commit()
}

func (v *Vault) RecoverPersonal(ctx context.Context) error {
	_, err := v.store.writer.ExecContext(ctx, "UPDATE personal_records SET task=CASE task WHEN 'extracting' THEN 'review' ELSE '' END WHERE task IN ('extracting','pending','running','passed','capped')")
	return err
}
func (v *Vault) ExpirePersonal(ctx context.Context, s PersonalSource, now time.Time) error {
	_, err := v.store.writer.ExecContext(ctx, `UPDATE personal_records SET data=NULL,task='' WHERE source=? AND at<? AND data IS NOT NULL
 AND EXISTS(SELECT 1 FROM personal_sources WHERE id=? AND version=? AND locked=0)`, s.ID, now.AddDate(0, 0, -s.Days).UnixMilli(), s.ID, s.Version)
	return err
}
