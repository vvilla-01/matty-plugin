package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/mattermost/mattermost/server/public/model"
)

// What a copy of a picture is called, on the disk and to whoever saves it, and
// how what is known of it is kept to this server (keep_pictures.go).
//
// A name has 128 bits that nobody can tell from random ones: it is worked out
// from the picture's address with a secret of this server's, 256 random bits in
// the plugin's key-value store. So the server finds the copy of an address
// without a list of them, and somebody who has the files, a backup for one, and
// a guess at what was posted can't tell by a name whether they are right, as they
// could with a plain hash. (By the picture they can, if they load the address:
// pictures are not encrypted.) The two names of a picture come of the secret in two ways:
// the one in somebody's downloads is not the one on the disk.

// kvKeptPicturesSecret is the secret. Without it the copies are of no use: they
// are removed, and fetched again.
const kvKeptPicturesSecret = "kept_pictures_secret"

const (
	keptSecretBytes = 32
	keptNameBytes   = 16
)

var (
	errKeptSecretLost = errors.New("it could not be read back")
	errKeptSealed     = errors.New("not sealed by this server")
)

// keptNames is what the secret does.
type keptNames struct {
	files  []byte
	saved  []byte
	sealed cipher.AEAD
}

// keptPlace is where the copies are, and what they are called there.
type keptPlace struct {
	dir   string
	names *keptNames
}

func newKeptNames(secret []byte) (*keptNames, error) {
	block, err := aes.NewCipher(keptMAC(secret, "what is known of a copy"))
	if err != nil {
		return nil, err
	}
	sealed, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	return &keptNames{
		files:  keptMAC(secret, "a copy's file"),
		saved:  keptMAC(secret, "a picture that is saved"),
		sealed: sealed,
	}, nil
}

func keptMAC(secret []byte, of string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(of))

	return mac.Sum(nil)
}

// file is what the copy of the address key is called on the disk.
func (n *keptNames) file(key string) string {
	return hex.EncodeToString(keptMAC(n.files, key)[:keptNameBytes]) + mediaDiskExt
}

// save is what a browser calls the picture at the address key when it saves it,
// whatever it was called there.
func (n *keptNames) save(key, kind string) string {
	return hex.EncodeToString(keptMAC(n.saved, key)[:keptNameBytes]) + keptPictureEndings[kind]
}

var keptPictureEndings = map[string]string{
	"image/gif": ".gif", "image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp",
}

// sealedMore is how much longer something is once it is sealed.
func (n *keptNames) sealedMore() int { return n.sealed.NonceSize() + n.sealed.Overhead() }

// seal makes text readable to this server alone, and good for the file called
// name alone.
func (n *keptNames) seal(text []byte, name string) []byte {
	nonce := make([]byte, n.sealed.NonceSize(), len(text)+n.sealedMore())
	_, _ = rand.Read(nonce) // never fails

	return n.sealed.Seal(nonce, nonce, text, []byte(name))
}

func (n *keptNames) open(sealed []byte, name string) ([]byte, error) {
	if len(sealed) < n.sealedMore() {
		return nil, errKeptSealed
	}
	nonce, rest := sealed[:n.sealed.NonceSize()], sealed[n.sealed.NonceSize():]
	text, err := n.sealed.Open(nil, nonce, rest, []byte(name))
	if err != nil {
		return nil, errKeptSealed
	}

	return text, nil
}

// readKeptNames gets the secret, the first time there is a use for it. While that
// fails there are no copies to be had, and none is touched: it is tried again
// after a while.
func (p *Plugin) readKeptNames() {
	k := p.pictureKeeper()

	k.lock.Lock()
	now := k.now()
	due := k.started && k.client != nil && k.names == nil && !now.Before(k.namesAgain)
	if due {
		k.namesAgain = now.Add(keptPicturesLookAgain)
	}
	k.lock.Unlock()
	if !due {
		return
	}

	names, problem := (*keptNames)(nil), ""
	secret, err := p.keptPicturesSecret()
	if err == nil {
		names, err = newKeptNames(secret)
	}
	if err != nil {
		problem = "the secret their names are made with can't be had: " + err.Error()
	}

	k.lock.Lock()
	late := false
	if k.names == nil {
		late = names != nil && k.namesProblem != ""
		k.names, k.namesProblem = names, problem
		if late && k.problem == "" {
			// What the log says next is something else.
			k.told = false
		}
	}
	k.lock.Unlock()
	if !late {
		return
	}

	// What the start would have removed is still there.
	if _, running := k.begin(); running {
		go func() {
			defer k.pending.Done()
			p.safely("tidying the kept pictures", p.tidyPictureKeeper)
		}()
	}
}

// keptPicturesSecret is the secret, made by the first node that finds there is
// none. That it can't be read just now is no reason to make another.
func (p *Plugin) keptPicturesSecret() ([]byte, error) {
	kept, appErr := p.API.KVGet(kvKeptPicturesSecret)
	if appErr != nil {
		return nil, fmt.Errorf("reading it: %w", appErr)
	}
	if len(kept) == keptSecretBytes {
		return kept, nil
	}
	if len(kept) == 0 {
		kept = nil
	}

	secret := make([]byte, keptSecretBytes)
	_, _ = rand.Read(secret) // never fails
	written, appErr := p.API.KVSetWithOptions(kvKeptPicturesSecret, secret, model.PluginKVSetOptions{Atomic: true, OldValue: kept})
	if appErr != nil {
		return nil, fmt.Errorf("keeping it: %w", appErr)
	}
	if written {
		return secret, nil
	}

	// Another node was first: its secret is everybody's.
	kept, appErr = p.API.KVGet(kvKeptPicturesSecret)
	if appErr != nil {
		return nil, fmt.Errorf("reading another node's: %w", appErr)
	}
	if len(kept) != keptSecretBytes {
		return nil, errKeptSecretLost
	}

	return kept, nil
}
