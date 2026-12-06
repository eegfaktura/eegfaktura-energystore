package cmd

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The flags copied from Badger's info command have no effect but stay accepted.
func TestMetaAcceptsIgnoredBadgerFlags(t *testing.T) {
	err := metaCmd.ParseFlags([]string{
		"-s", "--histogram", "--show-keys", "--with-prefix", "CP", "-l", "00", "--show-meta=false", "--history",
		"--show-internal", "--read-only=false", "--truncate", "--enc-key=k", "--cv-mode=table", "--discard",
		"--external-magic=3",
	})
	require.NoError(t, err)
}
