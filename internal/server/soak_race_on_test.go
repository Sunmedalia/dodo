//go:build race

package server

import "time"

const defaultSoakMaxP95 = 5 * time.Second
