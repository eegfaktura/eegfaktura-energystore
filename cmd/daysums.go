package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"at.ourproject/energystore/store/ebow"
)

func init() {
	RootCmd.AddCommand(dropDaySumsCmd)
}

var dropDaySumsCmd = &cobra.Command{
	Use:   "daysums-drop",
	Short: "Delete all day sums of a community",
	Long: `
This command deletes every stored day sum (keys DAY/jjjj/mm/tt) of the community. The energy report computes
them again from the rows when it next needs them. Use it after rows were changed past the energystore (a
restored backup, a copied store) and before an older energystore version runs on the store again.
`,
	RunE: handleDropDaySums,
}

func handleDropDaySums(cmd *cobra.Command, args []string) error {
	viper.Set("persistence.path", dir)

	db, err := ebow.OpenStorage(tenant, ecId)
	if err != nil {
		return err
	}
	defer db.Close()

	if err := db.DropDaySums(); err != nil {
		return err
	}
	fmt.Printf("Day sums of %s/%s deleted\n", tenant, ecId)
	return nil
}
