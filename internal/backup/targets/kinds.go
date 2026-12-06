package targets

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Field describes one setting of a target kind. The admin panel renders the
// form of a kind from these, so a new kind needs no new form.
type Field struct {
	// Name is the key in the values map, and the key of its label in the
	// admin panel's catalogues ("backupsField_<name>").
	Name string `json:"name"`
	// Secret fields are stored sealed and never read back.
	Secret bool `json:"secret"`
	// Required fields must be non-empty.
	Required bool `json:"required"`
	// Multiline is for a private key.
	Multiline bool `json:"multiline"`
}

// KindInfo describes a target kind.
type KindInfo struct {
	Kind   string  `json:"kind"`
	Fields []Field `json:"fields"`
	// Remote is true when archives leave the server's own disks, so that the
	// kind counts as an off-site copy.
	Remote bool `json:"remote"`
}

var (
	bucketRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{1,62}$`)
	prefixRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{0,200}$`)
)

var kinds = []KindInfo{
	{Kind: KindS3, Remote: true, Fields: []Field{
		{Name: "bucket", Required: true}, {Name: "endpoint"}, {Name: "region"}, {Name: "prefix"},
		{Name: "accessKeyId", Secret: true}, {Name: "secretAccessKey", Secret: true},
	}},
	{Kind: KindSFTP, Remote: true, Fields: []Field{
		{Name: "host", Required: true}, {Name: "port"}, {Name: "user", Required: true}, {Name: "dir"},
		{Name: "hostKey", Required: true},
		{Name: "password", Secret: true}, {Name: "privateKey", Secret: true, Multiline: true}, {Name: "keyPassphrase", Secret: true},
	}},
	{Kind: KindWebDAV, Remote: true, Fields: []Field{
		{Name: "url", Required: true}, {Name: "user"}, {Name: "password", Secret: true},
	}},
	{Kind: KindLocal, Fields: []Field{{Name: "dir", Required: true}}},
}

// Kinds lists the target kinds the admin panel can add and the fields of each.
func Kinds() []KindInfo { return append([]KindInfo(nil), kinds...) }

// KindOf returns the description of a kind.
func KindOf(kind string) (KindInfo, bool) {
	for _, k := range kinds {
		if k.Kind == kind {
			return k, true
		}
	}
	return KindInfo{}, false
}

// IsRemote reports whether a kind keeps archives off this server's disks.
func IsRemote(kind string) bool {
	k, ok := KindOf(kind)
	return ok && k.Remote
}

// Options are what Build cannot take from the values.
type Options struct {
	// S3PartSize is the size of one multipart part; zero means 16 MiB. Tests
	// use a small one.
	S3PartSize int
}

// Validate checks values against the kind: unknown names, missing required
// fields and the shape of each value. It makes no connection.
func Validate(kind string, values map[string]string) error {
	info, ok := KindOf(kind)
	if !ok {
		return fmt.Errorf("targets: unknown kind %q", kind)
	}
	known := map[string]Field{}
	for _, f := range info.Fields {
		known[f.Name] = f
	}
	for name := range values {
		if _, ok := known[name]; !ok {
			return fmt.Errorf("targets: %s has no field %q", kind, name)
		}
	}
	for _, f := range info.Fields {
		if f.Required && strings.TrimSpace(values[f.Name]) == "" {
			return &FieldError{Field: f.Name, Msg: "is required"}
		}
	}
	switch kind {
	case KindLocal:
		if !filepath.IsAbs(values["dir"]) {
			return &FieldError{Field: "dir", Msg: "must be an absolute path"}
		}
	case KindS3:
		if !bucketRe.MatchString(values["bucket"]) {
			return &FieldError{Field: "bucket", Msg: "is not a bucket name"}
		}
		if e := values["endpoint"]; e != "" {
			p, err := url.Parse(e)
			if err != nil || !p.IsAbs() || p.Host == "" || (p.Scheme != "https" && p.Scheme != "http") ||
				p.User != nil || p.RawQuery != "" || p.Fragment != "" {
				return &FieldError{Field: "endpoint", Msg: "must be an HTTP or HTTPS URL without credentials or query parameters"}
			}
			if err := CheckEndpointScheme(p); err != nil {
				return &FieldError{Field: "endpoint", Msg: err.Error()}
			}
		}
		if p := values["prefix"]; !prefixRe.MatchString(p) || strings.Contains(p, "..") {
			return &FieldError{Field: "prefix", Msg: "may contain letters, digits and . _ - /, and no .."}
		}
		if (values["accessKeyId"] == "") != (values["secretAccessKey"] == "") {
			return &FieldError{Field: "secretAccessKey", Msg: "must be set together with the access key id, or neither to use the server's AWS credentials"}
		}
	case KindSFTP:
		if p := values["port"]; p != "" {
			if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
				return &FieldError{Field: "port", Msg: "must be a number between 1 and 65535"}
			}
		}
		if strings.ContainsAny(values["host"], " /@") {
			return &FieldError{Field: "host", Msg: "must be a host name or an address"}
		}
		if _, err := ParseFingerprint(values["hostKey"]); err != nil {
			return &FieldError{Field: "hostKey", Msg: err.Error()}
		}
		if values["password"] == "" && values["privateKey"] == "" {
			return &FieldError{Field: "password", Msg: "needs a password or a private key"}
		}
	case KindWebDAV:
		if _, err := parseWebDAVURL(values["url"]); err != nil {
			return &FieldError{Field: "url", Msg: err.Error()}
		}
	}
	return nil
}

// FieldError names the field of a form that is wrong.
type FieldError struct {
	Field string
	Msg   string
}

func (e *FieldError) Error() string { return e.Field + " " + e.Msg }

// Build makes the target of a kind from its values. It makes no connection.
func Build(ctx context.Context, kind string, values map[string]string, o Options) (Target, error) {
	if err := Validate(kind, values); err != nil {
		return nil, err
	}
	switch kind {
	case KindLocal:
		return &Local{Dir: values["dir"]}, nil
	case KindS3:
		return NewS3(ctx, S3Config{
			Bucket: values["bucket"], Endpoint: values["endpoint"], Region: values["region"], Prefix: values["prefix"],
			AccessKeyID: values["accessKeyId"], SecretAccessKey: values["secretAccessKey"], PartSize: o.S3PartSize,
		})
	case KindSFTP:
		port := 22
		if values["port"] != "" {
			port, _ = strconv.Atoi(values["port"])
		}
		return NewSFTP(SFTPConfig{
			Host: values["host"], Port: port, User: values["user"], Dir: values["dir"], HostKey: values["hostKey"],
			Password: values["password"], PrivateKey: values["privateKey"], KeyPassphrase: values["keyPassphrase"],
		})
	case KindWebDAV:
		return NewWebDAV(WebDAVConfig{URL: values["url"], User: values["user"], Password: values["password"]})
	}
	return nil, errors.New("targets: unknown kind " + kind)
}
