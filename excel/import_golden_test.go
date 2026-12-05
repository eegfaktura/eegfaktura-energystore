package excel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"
	"testing"

	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
	"github.com/stretchr/testify/require"
)

// Imports the test workbooks into a store and pins what the store holds afterwards: the meta record and every
// row, as a hash of their JSON. The golden values were recorded before the header handling of the import was
// rewritten (CQ 261205-mm3-7); they change only if the import changes what it stores.
func TestImportStoresWhatItStored(t *testing.T) {
	raw, err := os.ReadFile("testdata/import_golden.json")
	require.NoError(t, err)
	var golden map[string]struct {
		Rows   int    `json:"rows"`
		Meters int    `json:"meters"`
		Sha256 string `json:"sha256"`
	}
	require.NoError(t, json.Unmarshal(raw, &golden))

	for _, name := range []string{
		"221220 Testdaten Energiegemeinschaft 04-10 bis 18-12",
		"ShortTest-Energiedaten New",
		"ShortTest-Energiedaten-double-ids",
		"ShortTest-EnergiedatenExtention",
	} {
		t.Run(name, func(t *testing.T) {
			db, err := ebow.OpenStorageTest("golden", "ecid", t.TempDir())
			require.NoError(t, err)
			defer db.CloseTestDriver()

			f, err := OpenExceFile("../test/" + name + ".xlsx")
			require.NoError(t, err)
			defer f.Close()
			require.NoError(t, ImportExcelEnergyFileNew(context.Background(), f, "Energiedaten", db))

			meta, err := db.GetMeta(model.MetaRecordId)
			require.NoError(t, err)
			// the meta record lists the metering points in map order
			sort.Slice(meta.CounterPoints, func(i, j int) bool { return meta.CounterPoints[i].ID < meta.CounterPoints[j].ID })
			h := sha256.New()
			enc := json.NewEncoder(h)
			require.NoError(t, enc.Encode(meta))
			mj, _ := json.Marshal(meta)
			t.Logf("META %s", mj)

			rows := 0
			iter := db.GetLinePrefix("CP")
			defer iter.Close()
			var line model.RawSourceLine
			for iter.Next(&line) {
				require.NoError(t, enc.Encode(line))
				rows++
			}
			require.NoError(t, iter.Err())

			got := golden[name]
			require.Equal(t, got.Rows, rows, "rows; meters %d, sha256 %s", len(meta.CounterPoints), hex.EncodeToString(h.Sum(nil)))
			require.Equal(t, got.Meters, len(meta.CounterPoints))
			require.Equal(t, got.Sha256, hex.EncodeToString(h.Sum(nil)))
		})
	}
}
