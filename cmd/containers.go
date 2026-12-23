package cmd

import (
	"errors"
	"os"

	"github.com/NodokaQwQ/EasyNetworkBuilder-Node/containers"
	"github.com/spf13/cobra"
)

func init() {
	RootCmd.AddCommand(&cobra.Command{Use: "host-compose-helper", Hidden: true, RunE: func(_ *cobra.Command, _ []string) error {
		if err := containers.ComposeHelper(os.Stdin, os.Stdout); err != nil {
			return errors.New("host Compose operation failed")
		}
		return nil
	}})
}
