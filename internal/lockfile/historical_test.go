package lockfile

import (
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/presets"
)

// Frozen before v0.5.0. Cover both the embedded source and the full serialized
// lock, including the policy digest and an existing skill without a SHA.
func TestHistoricalPresetAndLockBytes(t *testing.T) {
	for _, tc := range []struct{ ref, preset, lock string }{
		{"builtin:base@1.0.0", "bea6c9e841864f66a22aca5675497df75f6a98c82ff07bb753f045abb376c333", "272df3b48dcb8f92d9ed787aa470426ae80e7b824de175fb02a018c3858cfcf6"},
		{"builtin:base@1.1.0", "1f6b643b4d68710908e839144300d678ea0c78d2edf51b7a99979ea1c7d87a45", "ce7960efb2b14e66dbbde910cdbd6b568813a4f58d2d7a70d9470acde37f4fa2"},
		{"builtin:base@1.2.0", "f705e51f52bbe82b3974fdff65456e8594daf9cf41758a231c547aa04149467d", "c71769eccd0d9ace90a6fb738bc8a1ca38ab6c4308b97c62716b043fc0910311"},
		{"builtin:app-ts@1.0.0", "dd7e7093a8522c523de8a89ab29cef926b24cde97ae7d84f8c6514fed983d4fb", "c874d9585c0b79b39ac06904a5edcc9f147ac11e97def61d481fb283f9a97a43"},
		{"builtin:app-ts@1.1.0", "e94d68eea5725b43d6b14730c9e5f988a46781baf3cde010c0c2ee2f7cf1dfe9", "c140d8eff5e2b6a0607209206db5f977b40ead689e86194a6012463ca3bbc71b"},
		{"builtin:app-ts@1.2.0", "9be7f35aa01f92ecb440028365327485a85bafdbf20167ae236085d7b7c7e5c2", "20a59e4520b7c427e1753a01130a2c86624b6c4516bfbb4b5b84602cb7ac96cd"},
		{"builtin:app-ui@1.2.0", "3e0a4ea6336cbc12472a5621c75d41d5087e2e624bca1cc2131e3a7f15b3c5ed", "ff1f1ab129839bbbfee34d3fe37c9506a0dd3f5520bfbb3bcbb4538e43319081"},
		{"builtin:polyglot-native@1.0.0", "ea2c2c6b8da01a7d24e0018ba4ba280dfbc88fe7d306b8d6b690e000d427b2f9", "f5ccae81189c1c0b622c7a3d0765e579383b29bfdd090a7417a63ff7dafbf81c"},
		{"builtin:polyglot-native@1.1.0", "79620eac350c3b37917b09fb257daeac07327aadb4c19cf57c71296a9c720401", "04a2942f5fd7531d561f7597b442ad4db3238f11b8a6994353d93fa3de1dc60f"},
		{"builtin:polyglot-native@1.2.0", "0e659769033a795d269dd4ca5f34f5edfd6cd229ab95366fefcc3f9bb1994ee1", "6abcf7c3d28032915d029124d4064b5df2f32b7752826c3ef6cbd66d26ce2eed"},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			p, err := presets.Resolve(tc.ref)
			if err != nil {
				t.Fatal(err)
			}
			raw := []byte("schema_version: '1'\nextends: " + tc.ref + "\nskills: [{id: existing, source: repo, kind: invariant}]\n")
			resolved, err := config.Load(t.TempDir(), config.LoadOptions{Mode: "ci", Offline: true, HasRootBytes: true, OverrideRootRaw: raw})
			if err != nil {
				t.Fatal(err)
			}
			data, err := Marshal(Generate(resolved))
			if err != nil {
				t.Fatal(err)
			}
			if got := sha256Hex(data); p.SHA256 != tc.preset || got != tc.lock {
				t.Errorf("golden %q %q %q", tc.ref, p.SHA256, got)
			}
		})
	}
}
