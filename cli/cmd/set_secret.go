// Copyright (c) Codesphere Inc.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/codesphere-cloud/oms/cli/cmd/util"
	"github.com/codesphere-cloud/oms/internal/installer/files"
	"github.com/codesphere-cloud/oms/internal/installer/vault"
	"github.com/codesphere-cloud/oms/internal/prompt"
	"github.com/spf13/cobra"
)

type setSecretOptions struct {
	vaultPath, vaultType, ageKey string
	file, env, fileName          string
	stdin                        bool
}

func addSetCmd(root *cobra.Command) {
	set := &cobra.Command{Use: "set", Short: "Set installation values"}
	util.AddCmd(root, set)

	var opts setSecretOptions

	secret := &cobra.Command{
		Use:   "secret NAME",
		Short: "Add or update a secret in the installation vault",
		Long: `Add or update a vault secret. With no source flag, enter one hidden line.
For multiline values such as TLS certificates, use --file, --env or --stdin.
These preserve whitespace, including a final newline. Empty values are rejected.
New entries store a password unless --file-name specifies a vault file entry.
Updates preserve the existing username or file name.`,
		Example: `  oms set secret apiToken
  oms set secret apiToken --env API_TOKEN
  oms set secret tlsCert --file tls.crt --file-name tls.crt
  oms set secret tlsCert --stdin < renewed.crt`,
		Args: cobra.ExactArgs(1),
		RunE: opts.run,
	}
	flags := secret.Flags()
	flags.StringVar(&opts.vaultPath, "vault", "prod.vault.yaml", "Vault file to load or create")
	flags.StringVar(&opts.vaultType, "vault-type", "sops", "Vault storage type (sops or unencrypted plain)")
	flags.StringVar(&opts.ageKey, "age-key", "", "Path to the SOPS age key")
	flags.StringVar(&opts.file, "file", "", "Read the value from this file")
	flags.StringVar(&opts.env, "env", "", "Read the value from this environment variable")
	flags.BoolVar(&opts.stdin, "stdin", false, "Read the value from standard input until EOF")
	flags.StringVar(&opts.fileName, "file-name", "", "File name to store for a new file entry")
	secret.MarkFlagsMutuallyExclusive("file", "env", "stdin")
	util.AddCmd(set, secret)
}

func (o *setSecretOptions) run(cmd *cobra.Command, args []string) error {
	name := args[0]
	if strings.TrimSpace(name) == "" {
		return errors.New("secret name must not be blank")
	}

	store, err := vault.NewFromString(o.vaultType, vault.Options{Path: o.vaultPath, AgeKey: o.ageKey})
	if err != nil {
		return fmt.Errorf("open vault: %w", err)
	}

	value, err := o.readValue(cmd)
	if err != nil {
		return fmt.Errorf("read secret: %w", err)
	}

	if value == "" {
		return errors.New("secret value must not be empty")
	}

	data, err := store.LoadOrCreate()
	if err != nil {
		return fmt.Errorf("load vault: %w", err)
	}

	if err := o.update(data, name, value); err != nil {
		return err
	}

	if err := store.Save(data); err != nil {
		return fmt.Errorf("save vault: %w", err)
	}

	return nil
}

func (o *setSecretOptions) update(data *files.InstallVault, name, value string) error {
	entry := files.SecretEntry{Name: name}
	if existing := data.GetSecret(name); existing != nil {
		entry = *existing
		if o.fileName != "" && (entry.File == nil || entry.File.Name != o.fileName) {
			return errors.New("--file-name conflicts with the existing vault entry")
		}
	} else if o.fileName != "" {
		entry.File = &files.SecretFile{Name: o.fileName}
	}

	if entry.File != nil {
		entry.File.Content = value
	} else {
		if entry.Fields == nil {
			entry.Fields = &files.SecretFields{}
		}

		entry.Fields.Password = value
	}

	data.SetSecret(entry)

	return nil
}

func (o *setSecretOptions) readValue(cmd *cobra.Command) (string, error) {
	switch {
	case cmd.Flags().Changed("file"):
		data, err := os.ReadFile(o.file)
		if err != nil {
			return "", fmt.Errorf("read file: %w", err)
		}

		return string(data), nil
	case cmd.Flags().Changed("env"):
		value, ok := os.LookupEnv(o.env)
		if !ok {
			return "", fmt.Errorf("environment variable %q is unset", o.env)
		}

		return value, nil
	case o.stdin:
		data, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return "", fmt.Errorf("read stdin: %w", err)
		}

		return string(data), nil
	default:
		value, err := prompt.NewPrompter(cmd.Context(), true).Secret("Secret value")
		if err != nil {
			return "", fmt.Errorf("prompt for secret: %w", err)
		}

		return value, nil
	}
}
