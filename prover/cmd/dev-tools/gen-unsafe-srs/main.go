// Command gen-unsafe-srs generates INSECURE KZG SRS files for local testing.
//
// The toxic waste (tau) is drawn at random and discarded, but whoever runs the
// tool could have kept it: never use the output in production.
//
// The files are written in the memdump format and with the names that
// circuits.SRSStore expects (kzg_srs_canonical_<size>_<curve>_<tag>.memdump),
// so pointing the prover's assets_dir at the output directory's parent is
// enough to use them. Files that already exist are kept, so the tool can be
// rerun to fill in missing curves without regenerating the others.
package main

import (
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/consensys/gnark-crypto/ecc"
	kzg377 "github.com/consensys/gnark-crypto/ecc/bls12-377/kzg"
	kzg381 "github.com/consensys/gnark-crypto/ecc/bls12-381/kzg"
	kzg254 "github.com/consensys/gnark-crypto/ecc/bn254/kzg"
	kzgbw6 "github.com/consensys/gnark-crypto/ecc/bw6-761/kzg"
)

type curve struct {
	name  string // as used in the file name
	tag   string // ceremony tag expected by the SRSStore regexp
	field *big.Int
	gen   func(size uint64, tau *big.Int) (dumper, error)
}

type dumper interface {
	WriteDump(w io.Writer, maxPkPoints ...int) error
}

var curves = map[string]curve{
	"bn254": {"bn254", "aztec", ecc.BN254.ScalarField(), func(n uint64, t *big.Int) (dumper, error) {
		return kzg254.NewSRS(n, t)
	}},
	"bls12377": {"bls12377", "aleo", ecc.BLS12_377.ScalarField(), func(n uint64, t *big.Int) (dumper, error) {
		return kzg377.NewSRS(n, t)
	}},
	"bls12381": {"bls12381", "ethereum", ecc.BLS12_381.ScalarField(), func(n uint64, t *big.Int) (dumper, error) {
		return kzg381.NewSRS(n, t)
	}},
	"bw6761": {"bw6761", "celo", ecc.BW6_761.ScalarField(), func(n uint64, t *big.Int) (dumper, error) {
		return kzgbw6.NewSRS(n, t)
	}},
}

func main() {
	var (
		outDir    = flag.String("out", "prover-assets/kzgsrs", "output directory")
		curveList = flag.String("curves", "bn254,bls12377,bls12381,bw6761", "comma-separated curves to generate")
		logSize   = flag.Int("log-size", 27, "the SRS holds 2^log-size + 3 canonical points")
	)
	flag.Parse()

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		log.Fatal(err)
	}
	size := uint64(1)<<*logSize + 3

	for _, name := range strings.Split(*curveList, ",") {
		c, ok := curves[strings.TrimSpace(name)]
		if !ok {
			log.Fatalf("unknown curve %q", name)
		}
		path := filepath.Join(*outDir, fmt.Sprintf("kzg_srs_canonical_%d_%s_%s.memdump", size, c.name, c.tag))
		if _, err := os.Stat(path); err == nil {
			log.Printf("%s already exists, keeping it", path)
			continue
		}
		if err := generate(c, size, path); err != nil {
			log.Fatalf("%s: %v", c.name, err)
		}
	}
}

func generate(c curve, size uint64, path string) error {
	tau, err := rand.Int(rand.Reader, c.field)
	if err != nil {
		return err
	}
	log.Printf("generating %s SRS with %d points", c.name, size)
	start := time.Now()
	srs, err := c.gen(size, tau)
	if err != nil {
		return err
	}
	log.Printf("generated %s in %s, writing %s", c.name, time.Since(start).Round(time.Second), path)

	// Write to a temporary file and rename it, so that an interrupted run
	// never leaves a truncated file that a later run would keep.
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if err := srs.WriteDump(f); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
