//go:build !race

package server

import "time"

const defaultSoakMaxP95 = 1 * time.Second
