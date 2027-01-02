package daemoncli

// "homelabfs transaction" asks A's running daemon for one transaction (key all_origin_transactions, off by default; r15;
// docs/spec/Transactions/21-the-command.md).

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
)

const transactionHelp = `usage: homelabfs transaction --config FILE --volume UUID --number N rename [--replace] FROM TO
       homelabfs transaction --config FILE --volume UUID --number N link FROM TO
       homelabfs transaction --config FILE --volume UUID --number N status|cancel|retire

Run it at A, the node that orders the writes, with A's configuration and as the daemon's user,
whose rights it has in the volume. FROM and TO are paths from the root of the volume, as
/directory/file. Needs all_origin_transactions and all_origin_admin.

You choose the number: 1 for the first transaction of the volume, then 2, and so on. It is
what makes asking again safe: the same command with the same number is done once at most and
has the same answer, also behind a takeover. So if the outcome is unknown, or no answer
came, run the same command again; never take a new number for it. A number that was used for
another request is refused as number_taken, and one that is more than 1024 above the numbers
that were given up (see retire) as number_too_far: so no date or random number.

Once the volume went back to a snapshot, its numbers begin again at 1, and each command needs
--generation UUID: the answer rolled_back names it. Look at the files first: what a number from
before did is there if it was before the snapshot, and is gone if it came later.

A refused rename that was not claimed did nothing, and the same command may go later. One that
was claimed keeps its answer.

status  says what became of a number, and starts nothing.
cancel  ends a transaction that is not decided yet, and says what became of it. It does not
        block a number that was never asked for.
retire  gives up all numbers up to N. A volume keeps at most 256 answers, so do it from time
        to time, once nobody asks for those any more. One call takes at most 1024 numbers.

The daemon writes each request to its audit log, about 1 KB. When that is three quarters full,
it takes no more of these: stop the daemon, move the log away, and start it again.

Prints one JSON object. A rename or link that is not committed is an error too, and so is a
retire that did not come about.
`

// runTransaction sends the request to the running daemon of the configured node, and prints its answer.
func runTransaction(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("transaction", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() {
		_, _ = io.WriteString(stderr, transactionHelp)
		f.PrintDefaults()
	}
	config := f.String("config", "", "private version 1 JSON configuration file of A")
	volume := f.String("volume", "", "UUID of the volume")
	number := f.Uint64("number", 0, "number of the transaction, from 1 on")
	generation := f.String("generation", "", "recovery generation that the number is of, once the volume went back to a snapshot")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || *volume == "" || *number == 0 || f.NArg() == 0 {
		return errors.New("transaction requires --config FILE, --volume UUID and --number N, and then rename, link, status, cancel or retire")
	}
	r, err := transactionOf(f.Args(), stderr)
	if err != nil {
		return err
	}
	r.Volume, r.Number, r.Generation = *volume, *number, *generation
	c, err := withSockets(loadStatusConfig(ctx, *config))
	if err != nil {
		return err
	}
	if err := checkTransactionTarget(c, *volume); err != nil {
		return err
	}
	got, err := admin.CallTransaction(ctx, filepath.Join(c.ControlDir, serveAdminSocket), r)
	if err != nil {
		return err
	}
	return errors.Join(json.NewEncoder(output).Encode(got), notDone(r, got))
}

// transactionOf reads what the words behind the flags want.
func transactionOf(args []string, stderr io.Writer) (admin.TransactionRequest, error) {
	r := admin.TransactionRequest{Do: args[0]}
	f := flag.NewFlagSet("transaction "+r.Do, flag.ContinueOnError)
	f.SetOutput(stderr)
	paths := 0
	switch r.Do {
	case admin.TransactRename:
		f.BoolVar(&r.Replace, "replace", false, "replace what is at TO")
		paths = 2
	case admin.TransactLink:
		paths = 2
	case admin.TransactStatus, admin.TransactCancel, admin.TransactRetire:
	default:
		return r, fmt.Errorf("transaction: %q is not rename, link, status, cancel or retire", r.Do)
	}
	if err := f.Parse(args[1:]); err != nil {
		return r, err
	}
	if f.NArg() != paths {
		return r, fmt.Errorf("transaction %s takes %d paths, not %d", r.Do, paths, f.NArg())
	}
	if paths == 0 {
		return r, nil
	}
	r.From, r.To = f.Arg(0), f.Arg(1)
	_, from := admin.TransactionPath(r.From)
	_, to := admin.TransactionPath(r.To)
	return r, errors.Join(from, to)
}

// checkTransactionTarget says before anything is sent what the daemon would only call denied.
func checkTransactionTarget(c Config, volume string) error {
	if _, err := fsapi.ParseUUID(volume); err != nil {
		return fmt.Errorf("transaction: --volume %q: %w", volume, err)
	}
	switch {
	case !c.AllOriginTransactions || !c.AllOriginAdmin:
		return errors.New("transaction needs all_origin_transactions and all_origin_admin in the configuration")
	case volume != c.VolumeID:
		return fmt.Errorf("transaction: volume %s is not the one of this configuration, %s", volume, c.VolumeID)
	}
	return nil
}

// notDone is the error for a script: what was asked for did not come about, or nobody knows yet.
func notDone(r admin.TransactionRequest, got admin.Transaction) error {
	if got.Reason == admin.TransactionRolledBack {
		return fmt.Errorf("transaction %d: nothing was asked: the volume went back to a snapshot, and the number is not of its present generation. What became of it before that is not known here, so look at the files. For a transaction of now use --generation %s, with numbers from 1 on", r.Number, got.Generation)
	}
	wants := admin.TransactionCommitted
	switch r.Do {
	case admin.TransactStatus, admin.TransactCancel: // each answer is one
		return nil
	case admin.TransactRetire:
		wants = admin.TransactionRetired
	}
	again := "; run the same command again, with the same number"
	switch {
	case got.State == wants:
		return nil
	case got.State == admin.TransactionPending || got.State == admin.TransactionUnknown:
		return fmt.Errorf("transaction %d: the outcome is not known yet%s", r.Number, again)
	case got.State == admin.TransactionRetired:
		return fmt.Errorf("transaction %d: the number was given up, so nobody says any more what became of it", r.Number)
	case !got.Claimed && got.Reason == "unavailable":
		return fmt.Errorf("transaction %d: nothing was done, as the volume takes none now%s", r.Number, again)
	}
	return fmt.Errorf("transaction %d: nothing was done: %s, %s", r.Number, got.State, got.Reason)
}
