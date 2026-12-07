package admin

// The Encryption section (M5-S15, docs/SECURITY.md "Post-quantum"): which key
// exchange each outbound connection last negotiated, the "require hybrid"
// switch per class of destination, the inbound hop and the signing key.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pqsign"
	"github.com/Delogon/deskdb/internal/tlsseen"
	"github.com/Delogon/deskdb/internal/tlsserve"
)

// EncryptionDestination is one destination and the key exchange last seen.
type EncryptionDestination struct {
	Class       string `json:"class"`
	Destination string `json:"destination" doc:"The host, or the socket directory of a local database."`
	Transport   string `json:"transport" enum:"tls,ssh,unix,plaintext" doc:"tls and ssh are encrypted on the network, unix is a local socket (no network encryption needed), plaintext is not encrypted."`
	Group       string `json:"group,omitempty" doc:"The key exchange group (TLS) or algorithm (SSH) that was negotiated."`
	Hybrid      bool   `json:"hybrid" doc:"Whether it is a post-quantum hybrid, such as X25519MLKEM768."`
	TLSVersion  string `json:"tlsVersion,omitempty"`
	// Kind is the one word the panel shows: hybrid, classical, local or plaintext.
	Kind         string     `json:"kind" enum:"hybrid,classical,local,plaintext"`
	LastSeen     time.Time  `json:"lastSeen"`
	RefusedAt    *time.Time `json:"refusedAt,omitempty" doc:"The last time a connection was refused because the class requires a hybrid group."`
	RefusedGroup string     `json:"refusedGroup,omitempty"`
}

// EncryptionClass is the policy of one class of destination.
type EncryptionClass struct {
	Class         string `json:"class"`
	RequireHybrid bool   `json:"requireHybrid"`
	Setting       string `json:"setting" doc:"The setting or environment variable that holds the switch."`
	// Locked is true for the database link, whose switch is an environment variable.
	Locked bool `json:"locked"`
}

// EncryptionInbound is the browser-to-server hop.
type EncryptionInbound struct {
	// Mode is "proxy" when a reverse proxy ends TLS (DeskDB cannot see the hop)
	// or "builtin" when DeskDB serves HTTPS itself (DESKDB_TLS).
	Mode   string                `json:"mode" enum:"proxy,builtin"`
	Check  string                `json:"check" doc:"A command that shows the key exchange of the public address."`
	Groups []tlsserve.GroupCount `json:"groups" nullable:"false" doc:"Groups negotiated by browsers since the server started; only in builtin mode."`
}

// EncryptionSigning is the instance's signing key.
type EncryptionSigning struct {
	Available  bool     `json:"available"`
	KeyID      string   `json:"keyId,omitempty" doc:"The fingerprint printed in the recovery kit."`
	Algorithms []string `json:"algorithms" nullable:"false"`
}

// EncryptionStatus is the Encryption section.
type EncryptionStatus struct {
	Inbound      EncryptionInbound       `json:"inbound"`
	Destinations []EncryptionDestination `json:"destinations" nullable:"false"`
	Classes      []EncryptionClass       `json:"classes" nullable:"false"`
	Signing      EncryptionSigning       `json:"signing"`
}

// EncryptionPolicy changes the switch of one class.
type EncryptionPolicy struct {
	Class         string `json:"class" doc:"One of the classes in the status."`
	RequireHybrid bool   `json:"requireHybrid"`
}

type encryptionOutput struct{ Body EncryptionStatus }
type encryptionPolicyInput struct{ Body EncryptionPolicy }

func (o *Ops) registerEncryption(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/encryption", "getAdminEncryption",
			"The key exchange last negotiated with each destination, the require-hybrid switches, the inbound hop and the signing key"),
		adminroute.Guard(o.getEncryption))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPut, adminroute.Path+"/encryption/policy", "setAdminEncryptionPolicy",
			"Turn \"require a post-quantum hybrid key exchange\" on or off for one class of destination. Connections that do not negotiate one then fail."),
		adminroute.Guard(o.setEncryptionPolicy))
}

func destinationKind(d tlsseen.Observation) string {
	switch {
	case d.Transport == tlsseen.TransportUnix:
		return "local"
	case d.Transport == tlsseen.TransportPlaintext:
		return "plaintext"
	case d.Hybrid:
		return "hybrid"
	}
	return "classical"
}

// encryptionDestinations is what is stored, updated with what this process
// has seen since it started.
func encryptionDestinations(ctx context.Context, db tlsseen.DB) ([]EncryptionDestination, error) {
	stored, err := tlsseen.Load(ctx, db)
	if err != nil {
		return nil, err
	}
	merged := tlsseen.Default.Merged(stored)
	out := make([]EncryptionDestination, 0, len(merged))
	for _, d := range merged {
		out = append(out, EncryptionDestination{
			Class: d.Class, Destination: d.Destination, Transport: d.Transport, Group: d.Group, Hybrid: d.Hybrid,
			TLSVersion: d.TLSVersion, Kind: destinationKind(d), LastSeen: d.LastSeen, RefusedAt: d.RefusedAt, RefusedGroup: d.RefusedGroup,
		})
	}
	return out, nil
}

// InboundCheckCommand is the one-line check of the hop the server cannot see.
func InboundCheckCommand(origin string) string {
	host := "your-deskdb.example.com"
	port := "443"
	if u, err := url.Parse(origin); err == nil && u.Hostname() != "" {
		host = u.Hostname()
		if p := u.Port(); p != "" {
			port = p
		}
	}
	return fmt.Sprintf("openssl s_client -connect %s:%s -servername %s -groups X25519MLKEM768 </dev/null 2>&1 | grep -E 'Negotiated TLS1.3 group|Server Temp Key'", host, port, host)
}

func (o *Ops) encryptionStatus(ctx context.Context) (EncryptionStatus, error) {
	var st EncryptionStatus
	dests, err := encryptionDestinations(ctx, o.pool)
	if err != nil {
		return st, err
	}
	st.Destinations = dests
	st.Inbound = EncryptionInbound{Mode: "proxy", Check: InboundCheckCommand(o.cfg.PublicOrigin), Groups: []tlsserve.GroupCount{}}
	if o.cfg.TLS.Enabled() {
		st.Inbound.Mode = "builtin"
		if g := tlsserve.Groups(); g != nil {
			st.Inbound.Groups = g
		}
	}
	for _, class := range tlsseen.Classes {
		c := EncryptionClass{Class: class, Setting: tlsseen.SettingKey(class)}
		if class == tlsseen.ClassDatabase {
			c.Locked, c.Setting, c.RequireHybrid = true, tlsseen.DatabaseEnv, o.cfg.PostQuantum.DatabaseRequireHybrid
		} else if on, err := o.store.Bool(ctx, c.Setting); err == nil {
			c.RequireHybrid = on
		}
		st.Classes = append(st.Classes, c)
	}
	st.Signing = EncryptionSigning{Algorithms: []string{pqsign.AlgEd25519, pqsign.AlgMLDSA65}}
	if ids := pqsign.KeyIDs(ctx, o.pool); len(ids) > 0 {
		st.Signing.Available, st.Signing.KeyID = true, ids[len(ids)-1]
	}
	return st, nil
}

func (o *Ops) getEncryption(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*encryptionOutput, error) {
	st, err := o.encryptionStatus(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &encryptionOutput{Body: st}, nil
}

func (o *Ops) setEncryptionPolicy(ctx context.Context, in *encryptionPolicyInput, actor auth.Actor) (*encryptionOutput, error) {
	class := in.Body.Class
	if !tlsseen.Valid(class) {
		return nil, httpx.Err(kernel.Invalid("class: unknown class of destination"))
	}
	if class == tlsseen.ClassDatabase {
		return nil, httpx.Err(kernel.Conflict("The database link is set by the environment variable " + tlsseen.DatabaseEnv + "."))
	}
	if err := o.store.Update(ctx, actor.UserID, map[string]any{tlsseen.SettingKey(class): in.Body.RequireHybrid}); err != nil {
		return nil, httpx.Err(err)
	}
	return o.getEncryption(ctx, nil, actor)
}
