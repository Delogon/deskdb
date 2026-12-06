package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/db"
)

// M5-S13: `deskdb audit verify` checks the hash chain of the audit log against
// its anchors (docs/AUDIT.md, "Tamper evidence"). Integration adds the case
// line `case "audit": return auditCommand(ctx, rest, os.Environ(), stdout)` to
// main.go and a line to the usage text.

const auditUsage = "usage: deskdb audit verify [--json] [--anchor SEQ:HASH]"

// auditCommand runs the subcommands of `deskdb audit`.
func auditCommand(ctx context.Context, args, environ []string, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "verify" {
		return errors.New(auditUsage)
	}
	fs := flag.NewFlagSet("audit verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "print the result as JSON")
	anchor := fs.String("anchor", "", "also check a head noted elsewhere, as SEQ:HASH (from a backup manifest or an alert)")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return errors.New(auditUsage)
	}
	cfg, _, err := load(environ)
	if err != nil {
		return err
	}
	// Reading needs no more than the runtime role; the owner connection is
	// used when there is one, as the other maintenance commands do.
	pool, err := db.Open(ctx, cfg.AdminDatabaseURL(), 2)
	if err != nil {
		return err
	}
	defer pool.Close()
	keep, _, err := auditchain.EffectiveRetention(ctx, pool, cfg.AuditRetention, cfg.AuditRetentionSet)
	if err != nil {
		return err
	}
	res, err := auditchain.New(auditchain.Options{Pool: pool, Retention: keep, RetentionKnown: true}).Verify(ctx)
	if err != nil {
		return err
	}
	if *anchor != "" && res.Status != auditchain.StatusBroken {
		if b, err := checkNotedHead(ctx, pool, *anchor); err != nil {
			return err
		} else if b != nil {
			res.Status, res.Broken = auditchain.StatusBroken, b
		}
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			return err
		}
	} else {
		printVerification(stdout, res)
	}
	if res.Status == auditchain.StatusBroken {
		return errors.New("the audit log does not match its chain")
	}
	return nil
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// checkNotedHead compares a head from outside (a manifest, an alert) with the
// log.
func checkNotedHead(ctx context.Context, q rowQuerier, note string) (*auditchain.Broken, error) {
	seqText, hash, ok := strings.Cut(note, ":")
	seq, err := strconv.ParseInt(seqText, 10, 64)
	if !ok || err != nil || len(hash) != 64 {
		return nil, errors.New("--anchor must be SEQ:HASH with the 64 hex digits of the hash")
	}
	var head int64
	var got []byte
	if err := q.QueryRow(ctx, `SELECT COALESCE(max(seq), 0), (SELECT hash FROM deskdb.audit_events WHERE seq = $1) FROM deskdb.audit_events`, seq).Scan(&head, &got); err != nil {
		return nil, err
	}
	switch {
	case seq > head:
		return &auditchain.Broken{Seq: head + 1, Code: auditchain.CodeTailMissing,
			Detail: fmt.Sprintf("The head you noted is position %d, but the log ends at %d: the newest rows were removed.", seq, head)}, nil
	case got == nil:
		return nil, nil // pruned since: the pruning marker stands for it
	case auditchain.Hex(got) != strings.ToLower(hash):
		return &auditchain.Broken{Seq: seq, Code: auditchain.CodeAnchorMismatch,
			Detail: fmt.Sprintf("The row at position %d is not the one you noted.", seq)}, nil
	}
	return nil, nil
}

func printVerification(w io.Writer, r *auditchain.Verification) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format+"\n", a...) }
	switch r.Status {
	case auditchain.StatusOK:
		p("The audit log is intact: %d rows checked from position %d to %d, %d anchors and %d pruning markers match.",
			r.RowsChecked, r.FirstSeq, r.HeadSeq, r.AnchorsChecked, r.PruneMarkers)
	case auditchain.StatusPending:
		p("The audit log is intact as far as it is chained: %d rows checked.", r.RowsChecked)
		p("%d older rows are not chained yet: the job audit.backfill is still at work (it runs in the server). Run the check again after it.", r.PendingRows)
	default:
		p("The audit log is NOT intact.")
		b := r.Broken
		if b.ID != 0 {
			p("First broken row: id %d, position %d (%s).", b.ID, b.Seq, b.Code)
		} else {
			p("First broken position: %d (%s).", b.Seq, b.Code)
		}
		p("%s", b.Detail)
	}
	if r.HeadHash != "" {
		p("Head: position %d, hash %s", r.HeadSeq, r.HeadHash)
	}
	if r.Status != auditchain.StatusBroken && r.UnsignedAnchors > 0 {
		p("%d anchors have no signature.", r.UnsignedAnchors)
	}
}
