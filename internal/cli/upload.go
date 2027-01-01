package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mnhkahn/cyeam-cli/internal/cloudinary"
	"github.com/mnhkahn/cyeam-cli/internal/output"
	"github.com/spf13/cobra"
)

type uploadItemResult struct {
	File string `json:"file"`
	cloudinary.UploadResult
}

func newUploadCommand() *cobra.Command {
	var folder, publicID string
	var rawFormat bool
	cmd := &cobra.Command{
		Use:     "upload [-f FOLDER] [-r] <file-or-dir>...",
		Aliases: []string{"cloudinary"},
		Short:   "Upload files to Cloudinary (images converted to webp)",
		Long: `Upload local files to Cloudinary. Images are converted to webp on storage
unless -r/--raw is set. Directories upload their top-level files flat (no recursion,
hidden files skipped). Same public_id (filename without extension) overwrites.

Credentials come from CLOUDINARY_URL env var, or from ` + "`cyeam upload login`" + ` (stored in
the system keychain, falling back to ~/.cyeam/cloudinary.json with 0600 permissions).`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			if publicID != "" && len(args) != 1 {
				return fmt.Errorf("--public-id only supports a single file")
			}

			paths, err := expandUploadPaths(args)
			if err != nil {
				return err
			}
			if len(paths) == 0 {
				return fmt.Errorf("no files to upload")
			}

			creds, err := cloudinary.ResolveCredentials()
			if err != nil {
				return err
			}
			client := cloudinary.NewClient(creds)
			results := make([]uploadItemResult, 0, len(paths))
			for _, path := range paths {
				data, err := os.ReadFile(path)
				if err != nil {
					return fmt.Errorf("read %s: %w", path, err)
				}
				pid := ""
				if len(paths) == 1 {
					pid = publicID
				}
				res, err := client.Upload(cmd.Context(), cloudinary.UploadOptions{
					FilePath: path,
					Data:     data,
					Folder:   folder,
					PublicID: pid,
					Convert:  !rawFormat,
				})
				if err != nil {
					return err
				}
				results = append(results, uploadItemResult{File: path, UploadResult: res})
			}

			pretty, _ := cmd.Flags().GetBool("pretty")
			if pretty {
				for _, r := range results {
					if _, err := fmt.Fprintln(cmd.OutOrStdout(), r.SecureURL); err != nil {
						return err
					}
				}
				return nil
			}
			body, err := json.Marshal(results)
			if err != nil {
				return err
			}
			return output.WriteJSON(cmd.OutOrStdout(), body)
		},
	}
	cmd.Flags().StringVarP(&folder, "folder", "f", "uploads", "Cloudinary target folder")
	cmd.Flags().BoolVarP(&rawFormat, "raw", "r", false, "keep original format (skip webp conversion)")
	cmd.Flags().StringVar(&publicID, "public-id", "", "custom public_id (single file only)")

	cmd.AddCommand(newUploadLoginCommand())
	cmd.AddCommand(newUploadLogoutCommand())
	return cmd
}

func expandUploadPaths(inputs []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, input := range inputs {
		info, err := os.Stat(input)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", input, err)
		}
		if !info.IsDir() {
			if !info.Mode().IsRegular() {
				return nil, fmt.Errorf("not a regular file: %s", input)
			}
			add(input)
			continue
		}
		entries, err := os.ReadDir(input)
		if err != nil {
			return nil, err
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if e.Type().IsRegular() {
				add(filepath.Join(input, e.Name()))
			}
		}
	}
	return out, nil
}

func newUploadLoginCommand() *cobra.Command {
	var urlFlag string
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Save Cloudinary credentials (cloudinary://<api_key>:<api_secret>@<cloud_name>)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			raw := strings.TrimSpace(urlFlag)
			if raw == "" {
				data, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return err
				}
				raw = strings.TrimSpace(string(data))
			}
			creds, err := cloudinary.ParseURL(raw)
			if err != nil {
				return err
			}
			if err := cloudinary.StoreCredentials(creds); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Cloudinary credentials saved (cloud: %s)\n", creds.CloudName)
			return nil
		},
	}
	cmd.Flags().StringVar(&urlFlag, "url", "", "CLOUDINARY_URL value (or pipe it on stdin to avoid shell history)")
	return cmd
}

func newUploadLogoutCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Delete saved Cloudinary credentials",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cloudinary.DeleteCredentials(); err != nil {
				return err
			}
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "Saved Cloudinary credentials deleted.")
			return err
		},
	}
}
