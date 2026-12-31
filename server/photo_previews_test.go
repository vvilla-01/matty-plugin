package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	libwebp "github.com/gen2brain/webp"
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

// Four fields to tell a washed out picture by: black, white, red and a dark
// grey.
var photoFields = []color.RGBA{{0, 0, 0, 255}, {255, 255, 255, 255}, {255, 0, 0, 255}, {20, 20, 20, 255}}

func photoOfFields(width, height int) *image.RGBA {
	photo := image.NewRGBA(image.Rect(0, 0, width, height))
	for i, field := range photoFields {
		at := image.Rect(i%2*width/2, i/2*height/2, (i%2+1)*width/2, (i/2+1)*height/2)
		draw.Draw(photo, at, image.NewUniform(field), image.Point{}, draw.Src)
	}

	return photo
}

// The longest side of a preview here. Mattermost's is 1920, which the race
// detector takes minutes over.
const testPreviewSide = 640

// photoStore is Mattermost's file directory with a photo in it, and the
// previews Mattermost makes: the pixels as the library hands them over.
type photoStore struct {
	dir  string
	info *model.FileInfo
}

func newPhotoStore(t *testing.T, photo []byte, width, height int) *photoStore {
	t.Helper()

	store := &photoStore{dir: t.TempDir(), info: &model.FileInfo{
		Id: "file1", CreatorId: "author", MimeType: "image/webp", Size: int64(len(photo)), Width: width, Height: height, HasPreviewImage: true,
		Path: "20261228/file1/photo.webp", PreviewPath: "20261228/file1/photo_preview.jpg", ThumbnailPath: "20261228/file1/photo_thumb.jpg",
	}}
	require.NoError(t, os.MkdirAll(filepath.Join(store.dir, "20261228/file1"), 0o750))
	store.write(t, store.info.Path, photo)

	picture, err := webp.Decode(bytes.NewReader(photo))
	require.NoError(t, err)
	for name, across := range map[string]int{store.info.PreviewPath: min(width, testPreviewSide), store.info.ThumbnailPath: 120} {
		small := image.NewRGBA(image.Rect(0, 0, across, height*across/width))
		draw.CatmullRom.Scale(small, small.Rect, picture, picture.Bounds(), draw.Src, nil)
		var made bytes.Buffer
		require.NoError(t, jpeg.Encode(&made, small, &jpeg.Options{Quality: 90}))
		store.write(t, name, made.Bytes())
	}

	return store
}

func (s *photoStore) write(t *testing.T, name string, data []byte) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(s.dir, name), data, 0o600))
}

func (s *photoStore) read(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	require.NoError(t, err)

	return data
}

// fieldsOf is the colour in the middle of each of the four fields.
func (s *photoStore) fieldsOf(t *testing.T, name string) (size image.Point, fields []color.RGBA) {
	t.Helper()

	picture, err := jpeg.Decode(bytes.NewReader(s.read(t, name)))
	require.NoError(t, err)
	size = picture.Bounds().Size()
	for i := range photoFields {
		fields = append(fields, color.RGBAModel.Convert(picture.At(size.X/4+i%2*size.X/2, size.Y/4+i/2*size.Y/2)).(color.RGBA))
	}

	return size, fields
}

func requireFields(t *testing.T, want, got []color.RGBA, within float64) {
	t.Helper()
	for i := range want {
		require.InDelta(t, want[i].R, got[i].R, within, "field %d: %v", i, got)
		require.InDelta(t, want[i].G, got[i].G, within, "field %d: %v", i, got)
		require.InDelta(t, want[i].B, got[i].B, within, "field %d: %v", i, got)
	}
}

// photoNode is a plugin whose Mattermost keeps its files in the store.
func photoNode(t *testing.T, store *photoStore, driver string) *Plugin {
	t.Helper()

	api := &plugintest.API{}
	api.On("GetConfig").Return(&model.Config{FileSettings: model.FileSettings{DriverName: &driver, Directory: &store.dir}}).Maybe()
	api.On("GetFileInfo", "file1").Return(store.info, nil).Maybe()
	api.On("LogWarn", mock.Anything, "file_id", "file1", "error", mock.Anything).Maybe()
	api.On("GetFileInfo", mock.Anything).Return(nil, model.NewAppError("", "", nil, "", 404)).Maybe()

	p := &Plugin{}
	p.SetAPI(api)
	p.startPhotoPreviews()
	p.photoPreviews.Load().patience = 5 * time.Minute

	return p
}

func lossyPhoto(t *testing.T, width, height int) []byte {
	t.Helper()
	data, err := libwebp.Encode(photoOfFields(width, height), 90)
	require.NoError(t, err)

	return data
}

var washedOut = []color.RGBA{{16, 16, 16, 255}, {235, 235, 235, 255}, {239, 15, 14, 255}, {33, 33, 33, 255}}

func TestAPhotosPreviewsAreRightOnceItIsPosted(t *testing.T) {
	for name, size := range map[string]image.Point{"larger than a preview": {960, 540}, "a preview's size": {600, 450}, "odd": {641, 361}} {
		t.Run(name, func(t *testing.T) {
			photo := lossyPhoto(t, size.X, size.Y)
			store := newPhotoStore(t, photo, size.X, size.Y)
			p := photoNode(t, store, model.ImageDriverLocal)
			require.Equal(t, []string{"image/webp"}, p.photosWord())

			before, pale := store.fieldsOf(t, store.info.PreviewPath)
			requireFields(t, washedOut, pale, 4)
			thumbBefore, _ := store.fieldsOf(t, store.info.ThumbnailPath)

			p.rightPhotoPreviews("author", []string{"another", "file1"})

			after, right := store.fieldsOf(t, store.info.PreviewPath)
			require.Equal(t, before, after, "the size Mattermost made it")
			requireFields(t, photoFields, right, 4)
			thumbAfter, right := store.fieldsOf(t, store.info.ThumbnailPath)
			require.Equal(t, thumbBefore, thumbAfter)
			requireFields(t, photoFields, right, 6)

			require.Equal(t, photo, store.read(t, store.info.Path), "the photo itself is not touched")
			entries, err := os.ReadDir(filepath.Join(store.dir, "20261228/file1"))
			require.NoError(t, err)
			require.Len(t, entries, 3, "nothing left beside them")

			// Once more changes nothing: they are made from the photo, not
			// from what was there.
			p.rightPhotoPreviews("author", []string{"another", "file1"})
			_, again := store.fieldsOf(t, store.info.PreviewPath)
			require.Equal(t, right[0].R < 6, again[0].R < 6)
			requireFields(t, photoFields, again, 4)
		})
	}
}

func TestTheHookPutsPreviewsRightAndPostsTheMessage(t *testing.T) {
	store := newPhotoStore(t, lossyPhoto(t, 800, 600), 800, 600)
	p := photoNode(t, store, model.ImageDriverLocal)

	replaced, refusal := p.MessageWillBePosted(nil, &model.Post{UserId: "author", Message: "look", FileIds: []string{"file1"}})
	require.Nil(t, replaced)
	require.Empty(t, refusal)
	_, right := store.fieldsOf(t, store.info.PreviewPath)
	requireFields(t, photoFields, right, 4)
}

// withProfile is a WebP of 800 by 600 with a colour profile, whose length is
// odd, in the extended form.
func withProfile(plain []byte) []byte {
	header := []byte{'V', 'P', '8', 'X', 10, 0, 0, 0, 0x20, 0, 0, 0, 0x1f, 3, 0, 0x57, 2, 0, 'I', 'C', 'C', 'P', 3, 0, 0, 0, 1, 2, 3, 0}
	body := append(append([]byte("WEBP"), header...), plain[12:]...)

	return append(binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(len(body))), body...)
}

// losslessFields is the four fields at 800 by 600 as a lossless WebP.
const losslessFields = "UklGRnAAAABXRUJQVlA4TGMAAAAvH8OVAB8gEEiS2B91DYFAksT+qAsEkiT2R33+A81WgZm2bUZyJEdyCPrWEf2fgIl4EfmP//iP//iP//iP//iP//iP//iP/1qajfgR+Y//+I//+I//+I//+I//+I//+I//WhoA"

// losslessPhoto is that, whole or without its pixels: only the size and what
// kind of a picture it is.
func losslessPhoto(t *testing.T) (whole, sizeOnly []byte) {
	t.Helper()
	whole, err := base64.StdEncoding.DecodeString(losslessFields)
	require.NoError(t, err)

	return whole, whole[:12+8+5]
}

// Whether there is anything to put right is known from the names of a file's
// chunks, so a photo that is left alone is not decoded first. None of these
// could be.
func TestAPhotoLeftAloneIsNotDecoded(t *testing.T) {
	_, lossless := losslessPhoto(t)
	seeThrough := extendedWebP(t, 800, 600, 0x10, 'A', 'L', 'P', 'H', 2, 0, 0, 0, 0, 0)

	for name, photo := range map[string][]byte{
		"lossless":                      lossless,
		"lossless, with a profile":      withProfile(lossless),
		"see-through":                   seeThrough,
		"nothing after the first chunk": seeThrough[:30],
		"a chunk that never ends":       append(bytes.Clone(seeThrough[:30]), 'X', 'M', 'P', ' ', 0xff, 0xff, 0xff, 0xff, 0),
	} {
		_, err := decodePhoto(photo)
		require.ErrorIs(t, err, errPhotoLeftAlone, name)
	}
}

// A photo in a phone's wide colours carries their profile, in the extended form.
func TestAPhotoWithAColourProfileIsPutRightToo(t *testing.T) {
	photo := withProfile(lossyPhoto(t, 800, 600))

	store := newPhotoStore(t, photo, 800, 600)
	p := photoNode(t, store, model.ImageDriverLocal)
	p.rightPhotoPreviews("author", []string{"file1"})
	_, right := store.fieldsOf(t, store.info.PreviewPath)
	requireFields(t, photoFields, right, 4)
}

func TestAnEditThatAddsAPhotoPutsItsPreviewsRight(t *testing.T) {
	store := newPhotoStore(t, lossyPhoto(t, 800, 600), 800, 600)
	p := photoNode(t, store, model.ImageDriverLocal)
	post := func(files ...string) *model.Post {
		return &model.Post{Id: "post1", UserId: "author", Message: "look", FileIds: files}
	}

	before := store.read(t, store.info.PreviewPath)
	edited, refusal := p.MessageWillBeUpdated(nil, post("file1"), post("file1"))
	require.NotNil(t, edited)
	require.Empty(t, refusal)
	require.Equal(t, before, store.read(t, store.info.PreviewPath), "it was there before the edit")

	edited, refusal = p.MessageWillBeUpdated(nil, post("another", "file1"), post("another"))
	require.NotNil(t, edited)
	require.Empty(t, refusal)
	_, right := store.fieldsOf(t, store.info.PreviewPath)
	requireFields(t, photoFields, right, 4)
}

func TestPreviewsThatAreLeftAlone(t *testing.T) {
	unchanged := func(t *testing.T, store *photoStore, driver string) {
		t.Helper()
		before, thumb := store.read(t, store.info.PreviewPath), store.read(t, store.info.ThumbnailPath)
		photoNode(t, store, driver).rightPhotoPreviews("author", []string{"file1"})
		require.Equal(t, before, store.read(t, store.info.PreviewPath))
		require.Equal(t, thumb, store.read(t, store.info.ThumbnailPath))
	}
	lossy := lossyPhoto(t, 800, 600)

	for name, change := range map[string]func(info *model.FileInfo){
		"somebody else's":            func(info *model.FileInfo) { info.CreatorId = "another" },
		"in a message already":       func(info *model.FileInfo) { info.PostId = "post1" },
		"deleted":                    func(info *model.FileInfo) { info.DeleteAt = 1 },
		"said to be a JPEG":          func(info *model.FileInfo) { info.MimeType = "image/jpeg" },
		"without a thumbnail":        func(info *model.FileInfo) { info.ThumbnailPath = "" },
		"too large":                  func(info *model.FileInfo) { info.Size = maxPhotoBytes + 1 },
		"a photo that is not there":  func(info *model.FileInfo) { info.Path = "20261228/file2/photo.webp" },
		"a photo outside the folder": func(info *model.FileInfo) { info.Path = "../photo.webp" },
	} {
		t.Run(name, func(t *testing.T) {
			store := newPhotoStore(t, lossy, 800, 600)
			change(store.info)
			if store.info.ThumbnailPath == "" {
				thumb := "20261228/file1/photo_thumb.jpg"
				before := store.read(t, store.info.PreviewPath)
				photoNode(t, store, model.ImageDriverLocal).rightPhotoPreviews("author", []string{"file1"})
				require.Equal(t, before, store.read(t, store.info.PreviewPath))
				require.NotEmpty(t, store.read(t, thumb))
				return
			}
			unchanged(t, store, model.ImageDriverLocal)
		})
	}

	lossless, _ := losslessPhoto(t)
	for name, photo := range map[string][]byte{"a lossless one": lossless, "a lossless one with a colour profile": withProfile(lossless)} {
		t.Run(name, func(t *testing.T) {
			store := newPhotoStore(t, photo, 800, 600)
			_, right := store.fieldsOf(t, store.info.PreviewPath)
			requireFields(t, photoFields, right, 4)
			unchanged(t, store, model.ImageDriverLocal)
		})
	}
	t.Run("one that says which way up it goes", func(t *testing.T) {
		store := newPhotoStore(t, lossy, 800, 600)
		store.write(t, store.info.Path, extendedWebP(t, 800, 600, 0x08))
		unchanged(t, store, model.ImageDriverLocal)
	})
	t.Run("one that moves", func(t *testing.T) {
		store := newPhotoStore(t, lossy, 800, 600)
		store.write(t, store.info.Path, movingWebP(t, 800, 600))
		unchanged(t, store, model.ImageDriverLocal)
	})
	t.Run("another picture's preview", func(t *testing.T) {
		store := newPhotoStore(t, lossy, 800, 600)
		store.write(t, store.info.Path, lossyPhoto(t, 600, 800))
		unchanged(t, store, model.ImageDriverLocal)
	})
	t.Run("a link that leads out", func(t *testing.T) {
		store := newPhotoStore(t, lossy, 800, 600)
		outside := filepath.Join(t.TempDir(), "outside.jpg")
		require.NoError(t, os.Rename(filepath.Join(store.dir, store.info.PreviewPath), outside))
		require.NoError(t, os.Symlink(outside, filepath.Join(store.dir, store.info.PreviewPath)))
		unchanged(t, store, model.ImageDriverLocal)
	})
	t.Run("files kept elsewhere", func(t *testing.T) {
		store := newPhotoStore(t, lossy, 800, 600)
		require.Nil(t, photoNode(t, store, model.ImageDriverS3).photosWord())
		unchanged(t, store, model.ImageDriverS3)
	})
}

// While the server is busy with others' photos a message is not held up.
func TestABusyServerPostsAMessageAsItIs(t *testing.T) {
	store := newPhotoStore(t, lossyPhoto(t, 800, 600), 800, 600)
	p := photoNode(t, store, model.ImageDriverLocal)
	for range maxPhotosWaiting {
		p.photoPreviews.Load().waiting <- struct{}{}
	}

	before := store.read(t, store.info.PreviewPath)
	p.rightPhotoPreviews("author", []string{"file1"})
	require.Equal(t, before, store.read(t, store.info.PreviewPath))
}

func BenchmarkRightPhotoPreview(b *testing.B) {
	t := &testing.T{}
	data, err := libwebp.Encode(photoOfFields(2560, 1920), 90)
	require.NoError(b, err)
	store := newPhotoStore(t, data, 2560, 1920)
	for b.Loop() {
		require.NoError(b, rightPhotoPreview(store.dir, store.info))
	}
}
