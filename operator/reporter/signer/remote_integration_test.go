//go:build e2e.integration

package signer

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"pkg.akt.dev/node/v2/operator/reporter/signer/kmspb"
)

// kmsGateKey is one REPORTER_KMS_KEYS entry: a key ID and the scheme GetKey
// must report for it.
type kmsGateKey struct {
	id     string
	scheme kmspb.SignatureScheme
}

// parseKMSGateKeys reads REPORTER_KMS_KEYS entries of the form id:SCHEME,
// separated by commas. Empty entries are skipped.
func parseKMSGateKeys(t *testing.T, raw string) []kmsGateKey {
	t.Helper()

	var keys []kmsGateKey

	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		id, name, ok := strings.Cut(entry, ":")
		require.True(t, ok, "REPORTER_KMS_KEYS entry %q is not id:SCHEME", entry)

		scheme, known := kmspb.SignatureScheme_value[name]
		require.True(t, known, "REPORTER_KMS_KEYS entry %q names an unknown scheme", entry)

		keys = append(keys, kmsGateKey{
			id:     id,
			scheme: kmspb.SignatureScheme(scheme),
		})
	}

	return keys
}

// The release gate's environment variables.
const (
	envKMSAddr = "REPORTER_KMS_ADDR"
	envKMSCA   = "REPORTER_KMS_CA"
	envKMSKeys = "REPORTER_KMS_KEYS"
)

// TestRemoteAgainstKMS runs against the real Cosmos-KMS service provisioned by
// make test-reporter-integration. An explicitly selected integration test must
// fail if its service is missing.
func TestRemoteAgainstKMS(t *testing.T) {
	for _, name := range []string{envKMSAddr, envKMSCA, envKMSKeys} {
		require.NotEmpty(t, strings.TrimSpace(os.Getenv(name)), "%s is required; run make test-reporter-integration", name)
	}
	addr := os.Getenv(envKMSAddr)

	keys := parseKMSGateKeys(t, os.Getenv(envKMSKeys))
	require.NotEmpty(t, keys, "REPORTER_KMS_KEYS lists no keys")

	creds, err := remoteCredentials(RemoteOptions{CAFile: os.Getenv(envKMSCA)})
	require.NoError(t, err)

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(creds))
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	client := kmspb.NewSignerServiceClient(conn)

	for _, key := range keys {
		id := key.id

		t.Run(id, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			resp, err := client.GetKey(ctx, &kmspb.GetKeyRequest{Id: id})
			require.NoError(t, err)
			require.Equal(t, key.scheme, resp.GetKey().GetScheme())

			pub, err := parseRemoteKey(resp.GetKey().GetPubkey())
			require.NoError(t, err)
			reporter := sdk.AccAddress(pub.Address())

			s, err := NewRemote(ctx, RemoteOptions{
				Address: addr,
				KeyID:   id,
				CAFile:  os.Getenv(envKMSCA),
				Timeout: 30 * time.Second,
			}, reporter)
			require.NoError(t, err)
			defer closeSigner(t, s)

			require.True(t, s.Address().Equals(reporter))

			docs := [][]byte{[]byte("akt-reporter release gate sign doc")}

			switch key.scheme {
			case kmspb.SignatureScheme_ECDSA_SECP256K1:
				require.Equal(t, 4096, SignBytesLimit(s))
				docs = append(docs, []byte(strings.Repeat("a", 4096)))
			case kmspb.SignatureScheme_ECDSA_SECP256K1ETH:
				require.Equal(t, 0, SignBytesLimit(s))
				docs = append(docs, []byte(strings.Repeat("e", 16*1024)))
			}

			for _, signBytes := range docs {
				sig, err := s.Sign(ctx, signBytes)
				require.NoError(t, err, "sign %d bytes", len(signBytes))

				out, err := NormalizeAndVerify(s.PubKey(), signBytes, sig)
				require.NoError(t, err)
				require.Equal(t, sig, out)
			}
		})
	}
}
