// Adapted from gabehf/Koito internal/db/sqlite/album.go (Sqlite.AlbumsWithoutImages).
// fakedb returns one integer column per row; the other columns come from a fixture
// table keyed by that integer (see scanAlbum). models/catalog types are small stand-ins.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"

	_ "example.com/rescflow/internal/fakedb"
)

var mode string

type UUID string

type Album struct {
	ID             int32
	MbzID          *UUID
	Title          string
	Image          []string
	VariousArtists bool
	Artists        []string
}

type Sqlite struct {
	db *sql.DB
}

type albumFixture struct {
	mbzID, image, imageSrc sql.NullString
	variousArtists         int
	title                  string
}

var fixtures = map[int64]albumFixture{
	1: {sql.NullString{String: "3f2a-01", Valid: true}, sql.NullString{}, sql.NullString{}, 0, "Blue Train"},
	2: {sql.NullString{}, sql.NullString{}, sql.NullString{}, 1, "Jazz Classics"},
}

func scanAlbum(rows *sql.Rows, id *int32, mbzID, image, imageSrc *sql.NullString, various *int, title *string) error {
	var n int64
	var err error
	if mode == "badscan" {
		var extra int64
		err = rows.Scan(&n, &extra)
	} else {
		err = rows.Scan(&n)
	}
	if err != nil {
		return err
	}
	f := fixtures[n]
	*id = int32(n)
	*mbzID, *image, *imageSrc, *various, *title = f.mbzID, f.image, f.imageSrc, f.variousArtists, f.title
	return nil
}

func parseNullableUUID(s sql.NullString) *UUID {
	if !s.Valid || strings.TrimSpace(s.String) == "" {
		return nil
	}
	u := UUID(strings.ToLower(s.String))
	return &u
}

// buildImageList stands in for catalog.BuildImageList.
func buildImageList(id *UUID) []string {
	if id == nil {
		return nil
	}
	return []string{"small/" + string(*id), "large/" + string(*id)}
}

func (s *Sqlite) artistsForRelease(ctx context.Context, id int32) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.name FROM artist_releases ar JOIN artists a ON a.id = ar.artist_id WHERE ar.release_id = ?`, id)
	if err != nil {
		return nil, fmt.Errorf("artistsForRelease: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, fmt.Sprintf("artist-%d-%d", id, n))
	}
	return out, rows.Err()
}

func (s *Sqlite) AlbumsWithoutImages(ctx context.Context, from int32) ([]*Album, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, musicbrainz_id, image, image_source, various_artists, title FROM releases_with_title WHERE image IS NULL AND id > ? ORDER BY id ASC LIMIT 20`,
		from)
	if err != nil {
		return nil, fmt.Errorf("AlbumsWithoutImages: %w", err)
	}
	type albumRow struct {
		album          Album
		variousArtists int
	}
	var raw []albumRow
	for rows.Next() {
		var r albumRow
		var mbzID, image, imageSrc sql.NullString
		if err := scanAlbum(rows, &r.album.ID, &mbzID, &image, &imageSrc, &r.variousArtists, &r.album.Title); err != nil {
			rows.Close()
			return nil, err
		}
		r.album.MbzID = parseNullableUUID(mbzID)
		r.album.Image = buildImageList(parseNullableUUID(image))
		raw = append(raw, r)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var albums []*Album
	for _, r := range raw {
		a := r.album
		a.VariousArtists = r.variousArtists == 1
		a.Artists, err = s.artistsForRelease(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		albums = append(albums, &a)
	}
	return albums, rows.Err()
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	db, err := sql.Open("fakedb", "")
	if err != nil {
		fmt.Println("open failed")
		os.Exit(1)
	}
	defer db.Close()
	s := &Sqlite{db: db}
	albums, err := s.AlbumsWithoutImages(context.Background(), 0)
	fmt.Println("albums", len(albums), "err", err != nil)
	for _, a := range albums {
		mbz := "<nil>"
		if a.MbzID != nil {
			mbz = string(*a.MbzID)
		}
		fmt.Println(a.ID, a.Title, mbz, a.VariousArtists, strings.Join(a.Artists, "+"), len(a.Image))
	}
	fmt.Println("returned")
}
