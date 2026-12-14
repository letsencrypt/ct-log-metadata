// Command log-list-entry adds a new log to the mirror list
//
// This is more or less a CLI port of
// https://github.com/FiloSottile/mostly-harmless/tree/main/mtc-log-list.
package main

import (
	"bytes"
	"crypto/mldsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
)

const usage = `Usage: log-list-entry -ca-id CA_ID [-log-number N] -key FILE -contact CONTACT -comment COMMENT [flags]

Adds a new log to the mirror list. Run it from the root of the repository.

The key is an ML-DSA-44 public key. It is formatted as raw bytes, PEM, or DER.

Example:

  go run ./cmd/log-list-entry -ca-id 32473.1 -log-number 1 -key pub.pem \
      -contact security@example.com -comment "Example CA MTC issuer 1"

Flags:
`

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "log-list-entry: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	flag.Usage = func() {
		fmt.Fprint(os.Stderr, usage)
		flag.PrintDefaults()
	}
	caID := flag.String("ca-id", "", "trust anchor ID, without the 1.3.6.1.4.1. prefix (e.g. 32473.1)")
	logNum := flag.Uint("log-number", 1, "log number, in [1, 65535]")
	keyPath := flag.String("key", "", "path to the ML-DSA-44 public key")
	contact := flag.String("contact", "", "operator contact (URL or email)")
	comment := flag.String("comment", "", `description of the issuer, e.g. "Example CA MTC issuer 1"`)
	listPath := flag.String("list", "mirror/stg.log-list.txt", `log list file to append the entry to, or "-" to print it instead`)
	flag.Parse()
	if flag.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %q", flag.Args())
	}

	cosigner := "oid/1.3.6.1.4.1." + *caID
	if _, err := x509.ParseOID("1.3.6.1.4.1." + *caID); err != nil {
		return fmt.Errorf("-ca-id must be a dotted-decimal OID suffix such as 32473.1, got %q", *caID)
	}
	if *logNum < 1 || *logNum > 65535 {
		return fmt.Errorf("-log-number must be in [1, 65535], got %d", *logNum)
	}
	if *contact == "" {
		return errors.New("-contact is required")
	}
	if *keyPath == "" {
		return errors.New("-key is required")
	}
	if *comment == "" {
		return errors.New("-comment is required")
	}
	key, err := os.ReadFile(*keyPath)
	if err != nil {
		return fmt.Errorf("read key: %w", err)
	}
	vkey, err := makeVKey(cosigner, key)
	if err != nil {
		return err
	}
	origin := fmt.Sprintf("%s.0.%d", cosigner, *logNum)

	entry := fmt.Sprintf("# %s\nvkey %s\norigin %s\nqpd 86400\ncontact %s\n", *comment, vkey, origin, *contact)

	if *listPath == "-" {
		_, err = os.Stdout.WriteString(entry)
		return err
	}
	list, err := os.ReadFile(*listPath)
	if err != nil {
		return fmt.Errorf("read log list: %w", err)
	}
	list = append(bytes.TrimRight(list, "\n"), "\n\n"+entry...)
	if err := os.WriteFile(*listPath, list, 0o644); err != nil {
		return fmt.Errorf("write log list: %w", err)
	}
	fmt.Fprintf(os.Stderr, "Added %s to %s\n", origin, *listPath)
	return nil
}

func makeVKey(name string, input []byte) (string, error) {
	der := input
	if block, rest := pem.Decode(input); block != nil {
		if len(strings.TrimSpace(string(rest))) != 0 {
			return "", errors.New("PEM contains trailing data")
		}
		if block.Type != "PUBLIC KEY" {
			return "", fmt.Errorf("expected a PUBLIC KEY PEM block, got %q", block.Type)
		}
		der = block.Bytes
	} else if text := strings.Join(strings.Fields(string(input)), ""); text != "" {
		if decoded, err := base64.StdEncoding.DecodeString(text); err == nil {
			der = decoded
		}
	}
	var pk *mldsa.PublicKey
	if key, err := x509.ParsePKIXPublicKey(der); err == nil {
		var ok bool
		pk, ok = key.(*mldsa.PublicKey)
		if !ok {
			return "", fmt.Errorf("expected an ML-DSA-44 public key, got %T", key)
		}
		if pk.Parameters() != mldsa.MLDSA44() {
			return "", fmt.Errorf("expected an ML-DSA-44 public key, got %s", pk.Parameters())
		}
	} else {
		pk, err = mldsa.NewPublicKey(mldsa.MLDSA44(), der)
		if err != nil {
			return "", fmt.Errorf("parse ML-DSA-44 public key as SubjectPublicKeyInfo or raw key: %w", err)
		}
	}

	// c2sp.org/signed-note verifier key, with the c2sp.org/tlog-cosignature
	// ML-DSA-44 algorithm byte.
	key := append([]byte{0x06}, pk.Bytes()...)
	hash := sha256.Sum256(append([]byte(name+"\n"), key...))
	return fmt.Sprintf("%s+%x+%s", name, hash[:4], base64.StdEncoding.EncodeToString(key)), nil
}
