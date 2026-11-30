package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"at.ourproject/energystore/store/ebow"
)

var dropAllDaySums bool

func init() {
	RootCmd.AddCommand(dropDaySumsCmd)
	dropDaySumsCmd.Flags().BoolVar(&dropAllDaySums, "all", false,
		"Delete the day sums of every community under --dir (no --tenant, --ecId)")
}

var dropDaySumsCmd = &cobra.Command{
	Use:   "daysums-drop",
	Short: "Delete the day sums of one or all communities",
	Long: `
This command deletes every stored day sum (keys DAY/jjjj/mm/tt) of the community, or with --all of every
community store under --dir. Run it with energystore stopped. The energy report computes the sums again from the
rows when it next needs them. Use it after rows were changed past energystore (a restored backup, a copied
store) and, with --all, before an older energystore version runs on the stores.
`,
	PersistentPreRunE: validateDropDaySumsArgs,
	RunE:              handleDropDaySums,
}

func validateDropDaySumsArgs(cmd *cobra.Command, args []string) error {
	if !dropAllDaySums {
		return validateRootCmdArgs(cmd, args)
	}
	if dir == "" {
		return errors.New("--dir not specified")
	}
	if tenant != "" || ecId != "" {
		return errors.New("--all takes no --tenant or --ecId")
	}
	return nil
}

func handleDropDaySums(cmd *cobra.Command, args []string) error {
	viper.Set("persistence.path", dir)
	if !dropAllDaySums {
		// opening a directory that holds no store would create one in it
		if !isStore(filepath.Join(dir, strings.ToLower(tenant), ecId)) {
			return fmt.Errorf("no store %s/%s under %s", tenant, ecId, dir)
		}
		return dropDaySums(tenant, ecId)
	}

	tenants, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, tn := range tenants {
		if !tn.IsDir() {
			continue
		}
		ecIds, err := os.ReadDir(filepath.Join(dir, tn.Name()))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, ec := range ecIds {
			if !ec.IsDir() {
				continue
			}
			if !isStore(filepath.Join(dir, tn.Name(), ec.Name())) {
				fmt.Printf("Skipped %s/%s: no store (no MANIFEST)\n", tn.Name(), ec.Name())
				continue
			}
			errs = append(errs, dropDaySums(tn.Name(), ec.Name()))
		}
	}
	return errors.Join(errs...)
}

func dropDaySums(tenant, ecId string) error {
	db, err := ebow.OpenStorage(tenant, ecId)
	if err != nil {
		return fmt.Errorf("%s/%s: %w", tenant, ecId, err)
	}
	defer db.Close()

	if err := db.DropDaySums(); err != nil {
		return fmt.Errorf("%s/%s: %w", tenant, ecId, err)
	}
	fmt.Printf("Day sums of %s/%s deleted\n", tenant, ecId)
	return nil
}

// isStore: a Badger store directory holds a MANIFEST file.
func isStore(path string) bool {
	info, err := os.Stat(filepath.Join(path, "MANIFEST"))
	return err == nil && info.Mode().IsRegular()
}
