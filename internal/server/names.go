// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"math/rand/v2"
	"strings"
)

// Word lists for generated session labels ("calm-harbor"). nemo's own lists.
var (
	adjectives = strings.Fields(`amber azure bold brave bright brisk calm clear cool crisp
		deep eager early fair fast gentle golden grand green happy keen kind
		light lively lucky mellow merry mild misty noble quiet quick rapid
		silent silver steady still sunny swift tidy warm wild wise`)
	nouns = strings.Fields(`anchor aurora bay beacon brook canyon cedar cliff cloud comet
		coral cove creek delta dune ember falcon fern fjord forest glade
		harbor heron island lagoon lake maple meadow mesa moon ocean orchid
		pine reef ridge river sail shore sparrow spring summit tide valley
		willow`)
)

// generateLabel picks an unused "adjective-noun" label (TREE-LABEL-001).
// Called with s.mu held.
func (s *Server) generateLabel() string {
	for i := 0; i < 64; i++ {
		l := adjectives[rand.IntN(len(adjectives))] + "-" + nouns[rand.IntN(len(nouns))]
		if !s.labelInUse(l) {
			return l
		}
	}
	return adjectives[rand.IntN(len(adjectives))] + "-" + nouns[rand.IntN(len(nouns))] + "-" + shortRand()
}

func (s *Server) labelInUse(l string) bool {
	for _, x := range s.sessions {
		if strings.EqualFold(x.Label, l) {
			return true
		}
	}
	return false
}

func shortRand() string {
	const hex = "0123456789abcdef"
	b := make([]byte, 4)
	for i := range b {
		b[i] = hex[rand.IntN(16)]
	}
	return string(b)
}
