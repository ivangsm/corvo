package cli

import "flag"

const backupUsage = `Usage: corvo backup

Triggers an immediate SurrealDB backup on corvod (POST /v1/admin/backups).
Requires CORVO_TOKEN for an administrative human principal (owner or admin).
Prints backup metadata as JSON (filename, bytes, timestamp). Exits non-zero if
backups are disabled on the server or the request fails.
`

func (r *runner) cmdBackup(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	if err := parseFlags(fs, args, backupUsage); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.TriggerBackup(r.ctx)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}
