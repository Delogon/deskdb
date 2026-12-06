package alerts

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Notice tells the channels that leave the server (the webhook and the push
// URL, when they are set up) something that is no alarm, such as the daily
// anchor of the audit log (M5-S13). It is an info-level alert that opens and
// closes at once: it does not appear as a banner and no e-mail is sent, but the
// message reaches the receivers like any other alert (at most once per key and
// day) and stays in the alert history. A notice on a nil store does nothing.
func (s *Store) Notice(ctx context.Context, key string, args map[string]any) error {
	if s == nil {
		return nil
	}
	if key == "" || len(key) > 100 {
		return fmt.Errorf("alerts: the key must be 1 to 100 characters")
	}
	if args == nil {
		args = map[string]any{}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("alerts: encode the arguments of %s: %w", key, err)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		a, _, _, err := s.upsert(ctx, tx, key, SeverityInfo, raw)
		if err != nil {
			return err
		}
		st, err := s.state(ctx, tx)
		if err != nil {
			return err
		}
		if err := s.notifyPush(ctx, tx, a, st); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.instance_alerts SET cleared_at = $2 WHERE id = $1`, a.ID, s.now()); err != nil {
			return fmt.Errorf("alerts: close the notice %s: %w", key, err)
		}
		return nil
	})
}
