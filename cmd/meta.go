package cmd

import (
	"at.ourproject/energystore/model"
	"at.ourproject/energystore/store/ebow"
	"errors"
	"fmt"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"regexp"
	"sort"
)

var (
	meterId   string
	metaAttr  string
	metaValue string
)

func init() {
	RootCmd.AddCommand(metaCmd)
	// The flags of Badger's own info command, which this command once copied. They have no effect and stay
	// accepted (as deprecated, with a note on stderr) so that existing calls keep working.
	for _, f := range []struct {
		name, short string
		def         bool
	}{
		{"show-tables", "s", false}, {"histogram", "", false}, {"show-keys", "", false}, {"show-meta", "", true},
		{"history", "", false}, {"show-internal", "", false}, {"read-only", "", true}, {"truncate", "", false},
		{"discard", "", false},
	} {
		metaCmd.Flags().BoolP(f.name, f.short, f.def, "")
		_ = metaCmd.Flags().MarkDeprecated(f.name, "it has no effect")
	}
	for _, f := range []struct{ name, short, def string }{
		{"with-prefix", "", ""}, {"lookup", "l", ""}, {"enc-key", "", ""}, {"cv-mode", "", "none"},
	} {
		metaCmd.Flags().StringP(f.name, f.short, f.def, "")
		_ = metaCmd.Flags().MarkDeprecated(f.name, "it has no effect")
	}
	metaCmd.Flags().Uint16("external-magic", 0, "")
	_ = metaCmd.Flags().MarkDeprecated("external-magic", "it has no effect")

	metaCmd.AddCommand(metaSetCmd)
	metaSetCmd.Flags().StringVar(&meterId, "meter", "", "Meteringpoint to be modified")
	metaSetCmd.Flags().StringVar(&metaAttr, "attr", "", "Metadata Attribute")
	metaSetCmd.Flags().StringVar(&metaValue, "value", "", "Metadata Value")
}

var metaCmd = &cobra.Command{
	Use:   "meta",
	Short: "Meta info of persist metering points",
	Long: `
This command prints information about the metring key-value store.  It reads MANIFEST and prints its
info.
`,
	RunE: handleMeta,
}

var metaSetCmd = &cobra.Command{
	Use:   "set",
	Short: "Set Meta info attribute of persisted metering points",
	Long: `
This command prints information about the metring key-value store.  It reads MANIFEST and prints its
info.
`,
	RunE: setMeta,
}

func handleMeta(cmd *cobra.Command, args []string) error {
	viper.Set("persistence.path", dir)
	db, err := ebow.OpenStorage(tenant, ecId)
	if err != nil {
		return err
	}
	defer db.Close()

	m, err := db.GetMeta(model.MetaRecordId)
	if err != nil {
		return err
	}

	cps := m.CounterPoints
	sort.Slice(cps, func(i, j int) bool {
		return cps[i].ID < cps[j].ID
	})

	fmt.Printf("%3s|%33s|%12s|%4s|%10s|%22s|%12s\n", "Id", "Name", "Direction", "Idx", "Cnt", "Begin", "End")
	for _, cp := range cps {
		fmt.Printf("%3s|%33s|%12s|%4d|%10d|%22s|%12s\n", cp.ID, cp.Name, cp.Dir, cp.SourceIdx, cp.Count, cp.PeriodStart, cp.PeriodEnd)
	}

	return nil
}

func setMeta(cmd *cobra.Command, args []string) error {
	viper.Set("persistence.path", dir)
	db, err := ebow.OpenStorage(tenant, ecId)
	if err != nil {
		return err
	}
	defer db.Close()

	m, err := db.GetMeta(model.MetaRecordId)
	if err != nil {
		return err
	}

	metaSet := map[string]*model.CounterPointMeta{}
	for _, meta := range m.CounterPoints {
		metaSet[meta.Name] = meta
	}
	metaMeterId := metaSet[meterId]
	switch metaAttr {
	case "begin":
		if err := checkDateValue(metaValue); err != nil {
			return err
		}
		metaMeterId.PeriodStart = metaValue
	case "end":
		if err := checkDateValue(metaValue); err != nil {
			return err
		}
		metaMeterId.PeriodEnd = metaValue
	default:
		return fmt.Errorf("Unsupported metadata attribute %s", metaAttr)
	}

	return db.SetMeta(m)
}

func checkDateValue(date string) error {
	dateLine := regexp.MustCompile(`^[0-9]{2}.[0-9]{2}.[0-9]{4}\s[0-9]{2}:[0-9]{2}:[0-9]{2}$`)
	if dateLine.MatchString(date) {
		return nil
	}
	return errors.New("Wrong Date Format: Expected 'DD.MM.YYYY HH:MM:SS'")
}
