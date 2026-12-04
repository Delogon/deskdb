package automations

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// An automation's secret values live in one sealed JSON object (the column
// automations.secrets): the webhook trigger's URL token and signing secret
// under the keys below, and each secret header of a url.call step under the
// secretId the header carries.
const (
	keyHookToken   = "hook.token"
	keyHookSigning = "hook.signing"
)

// hookSecretPrefix marks a webhook trigger's signing secret, as deskdb's own
// webhook secrets are marked.
const hookSecretPrefix = "whsec_"

// errNoSecretKey says why a secret cannot be stored.
var errNoSecretKey = kernel.Invalid("Secrets cannot be stored because the server has no secret key. " +
	"The administrator sets DESKDB_SECRET_KEY to allow webhook triggers and secret headers.")

func secretsContext(id uuid.UUID) string { return "automation:" + id.String() + ":secrets" }

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never fails.
	return base64.RawURLEncoding.EncodeToString(b)
}

func hookHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// openSecrets unseals an automation's secret values. An automation without
// any has none.
func (s *Service) openSecrets(a stored) (map[string]string, error) {
	out := map[string]string{}
	if len(a.sealed) == 0 {
		return out, nil
	}
	if s.keyring == nil {
		return nil, errNoSecretKey
	}
	plain, err := s.keyring.Open(a.sealed, secretsContext(a.ID))
	if err != nil {
		return nil, fmt.Errorf("automations: open secrets: %w", err)
	}
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, fmt.Errorf("automations: read secrets: %w", err)
	}
	return out, nil
}

// sealSecrets takes the secret values out of an automation about to be
// stored. A secret header given with a value gets a new secretId and its
// value is kept sealed; one given with only the secretId of a value the
// automation already has keeps that value. A webhook trigger keeps its URL
// and signing secret, or gets new ones. Values nothing refers to any more are
// dropped. A kept value stays with the URL and header name it was stored for:
// when a step's URL or the header's name changed, the value must be given
// again, so whoever edits an automation cannot send another member's secret
// elsewhere. before are the actions as they were stored. It sets a.sealed
// and a.hookHash.
func (s *Service) sealSecrets(a *stored, previous map[string]string, before []api.AutomationAction, rotateHook bool) error {
	type origin struct{ url, header string }
	was := map[string]origin{}
	for _, def := range before {
		for _, h := range def.Headers {
			if h.Secret && h.SecretID != "" {
				was[h.SecretID] = origin{def.URL, strings.ToLower(h.Name)}
			}
		}
	}
	next := map[string]string{}
	for i := range a.Actions {
		for j := range a.Actions[i].Headers {
			h := &a.Actions[i].Headers[j]
			if !h.Secret {
				h.SecretID = ""
				continue
			}
			switch {
			case h.Value != "":
				h.SecretID = randomToken(12)
				next[h.SecretID] = h.Value
				h.Value = ""
			case h.SecretID != "" && previous[h.SecretID] != "" && !strings.HasPrefix(h.SecretID, "hook."):
				if was[h.SecretID] != (origin{a.Actions[i].URL, strings.ToLower(h.Name)}) {
					return kernel.Invalid(fmt.Sprintf("Step %d: the URL or the name of the secret header \"%s\" changed, so its value must be entered again.", i+1, h.Name))
				}
				next[h.SecretID] = previous[h.SecretID]
			default:
				return kernel.Invalid(fmt.Sprintf("Step %d: the secret header \"%s\" needs a value.", i+1, h.Name))
			}
		}
	}
	a.hookHash = nil
	if a.Trigger.Type == TriggerWebhookReceived {
		token, signing := previous[keyHookToken], previous[keyHookSigning]
		if token == "" || rotateHook {
			token = randomToken(32)
		}
		if signing == "" || rotateHook {
			signing = hookSecretPrefix + randomToken(32)
		}
		next[keyHookToken], next[keyHookSigning] = token, signing
		a.hookHash = hookHash(token)
	}
	a.sealed = nil
	if len(next) == 0 {
		return nil
	}
	if s.keyring == nil {
		return errNoSecretKey
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	a.sealed, err = s.keyring.Seal(raw, secretsContext(a.ID))
	return err
}

// present is an automation as the API shows it: with the address of its
// webhook trigger, which only those who manage it can read.
func (s *Service) present(a stored) (api.Automation, error) {
	out := a.Automation
	out.Webhook = nil
	if a.Trigger.Type != TriggerWebhookReceived || len(a.sealed) == 0 {
		return out, nil
	}
	secrets, err := s.openSecrets(a)
	if err != nil {
		return api.Automation{}, err
	}
	if token := secrets[keyHookToken]; token != "" {
		out.Webhook = &api.AutomationWebhook{
			URL:           s.origin + httpx.APIPrefix + "/hooks/" + token,
			SigningSecret: secrets[keyHookSigning],
			MaxBodyBytes:  MaxHookBody,
		}
	}
	return out, nil
}
