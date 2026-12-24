package smokeadapter

import (
	"encoding/json"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// Serve answers the one request on in with one receipt on out. No operation is built
// yet, so every valid request gets a terminal failure, and nothing is sent anywhere.
// An invalid request gets no receipt.
func Serve(in io.Reader, out io.Writer) error {
	req, err := labrunner.ReadSmokeRequest(in)
	if err != nil {
		return err
	}
	receipt := labrunner.RefusedSmokeReceipt(req, fmt.Sprintf("this adapter has only its transport (cw3 A1): %s is not built, nothing was sent", req.Operation))
	return json.NewEncoder(out).Encode(receipt)
}
