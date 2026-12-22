/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package blocksdk

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
)

// derive is a key for one purpose. BLOCK_SECRET itself is used for nothing
// else, so that what one purpose gives away says nothing about another.
func (b *Block) derive(purpose string) []byte {
	mac := hmac.New(sha256.New, b.secret)
	mac.Write([]byte(purpose))
	return mac.Sum(nil)
}

func (b *Block) sealer() cipher.AEAD {
	block, err := aes.NewCipher(b.derive("seal"))
	if err != nil {
		panic(err) // the key is always 32 bytes
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		panic(err)
	}
	return aead
}

// Seal encrypts what the database may hold only unreadably: an address, a
// message. about is what it belongs to, the row's id for example; the same is
// needed to open it, so that one row's cannot be put in another.
func (b *Block) Seal(plain []byte, about string) []byte {
	return b.sealer().Seal(nil, nil, plain, []byte(about))
}

// Open is the reverse of Seal.
func (b *Block) Open(sealed []byte, about string) ([]byte, error) {
	plain, err := b.sealer().Open(nil, nil, sealed, []byte(about))
	if err != nil {
		return nil, errors.New("blocksdk: this was sealed with another BLOCK_SECRET, or for something else")
	}
	return plain, nil
}

// Fingerprint is the same for the same data and cannot be guessed back to it,
// not even for a phone number, without BLOCK_SECRET.
func (b *Block) Fingerprint(data []byte) []byte {
	mac := hmac.New(sha256.New, b.derive("fingerprint"))
	mac.Write(data)
	return mac.Sum(nil)
}

// SigningKey signs what the block says is so, for anybody who has its public
// half to check. It follows BLOCK_SECRET: whoever keeps signatures for years
// keeps the public keys with them.
func (b *Block) SigningKey() ed25519.PrivateKey { return ed25519.NewKeyFromSeed(b.derive("signing")) }

type job struct {
	name     string
	interval time.Duration
	run      func(context.Context) error
}

// Every runs fn again and again while the block serves. name must be a
// constant: it is a metric's label. A block runs in several copies, so fn
// claims its work in the database (FOR UPDATE SKIP LOCKED).
func (b *Block) Every(name string, interval time.Duration, fn func(context.Context) error) {
	b.jobs = append(b.jobs, job{name, interval, fn})
}

func (b *Block) startJobs(ctx context.Context) {
	for _, j := range b.jobs {
		async.Every(ctx, j.name, j.interval, j.run, async.RunFirst())
	}
}
