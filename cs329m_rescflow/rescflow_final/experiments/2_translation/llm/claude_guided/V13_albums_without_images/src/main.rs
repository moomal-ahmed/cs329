// Translation of V13_albums_without_images (gabehf/Koito Sqlite.AlbumsWithoutImages).
//
// RescFlow plans:
// - `rows` in artistsForRelease: category A, ROWS_GUARD — `defer rows.Close()` is a guard.
// - `rows` in AlbumsWithoutImages: category A, EXPLICIT_CLOSE — the rows are owned and moved
//   into `close_rows` exactly where Go calls `rows.Close()`; no guard.
// - `db`: category A, OWNED_GUARD — `defer db.Close()` is a guard at main scope.

use rescflow_rt::sql::{self, Db, Value};
use rescflow_rt::{go, DeferOwn};
use std::io;
use std::rc::Rc;

type Uuid = String;

#[derive(Clone, Default)]
struct Album {
    id: i32,
    mbz_id: Option<Uuid>,
    title: String,
    image: Vec<String>,
    various_artists: bool,
    artists: Vec<String>,
}

struct Sqlite<'a> {
    db: &'a Db,
}

#[derive(Clone, Default)]
struct NullString {
    string: String,
    valid: bool,
}

#[derive(Clone, Default)]
struct AlbumFixture {
    mbz_id: NullString,
    image: NullString,
    image_src: NullString,
    various_artists: i64,
    title: String,
}

fn fixture(n: i64) -> AlbumFixture {
    match n {
        1 => AlbumFixture {
            mbz_id: NullString { string: "3f2a-01".into(), valid: true },
            image: NullString::default(),
            image_src: NullString::default(),
            various_artists: 0,
            title: "Blue Train".into(),
        },
        2 => AlbumFixture {
            mbz_id: NullString::default(),
            image: NullString::default(),
            image_src: NullString::default(),
            various_artists: 1,
            title: "Jazz Classics".into(),
        },
        _ => AlbumFixture::default(),
    }
}

fn scan_album(
    rows: &sql::Rows,
    id: &mut i32,
    mbz_id: &mut NullString,
    image: &mut NullString,
    image_src: &mut NullString,
    various: &mut i64,
    title: &mut String,
    mode: &str,
) -> go::Error {
    let mut n: i64 = 0;
    let err = if mode == "badscan" { sql::scan_n(Some(rows), 2) } else { sql::scan_int(Some(rows), &mut n) };
    if err.is_some() {
        return err;
    }
    let f = fixture(n);
    *id = n as i32;
    *mbz_id = f.mbz_id;
    *image = f.image;
    *image_src = f.image_src;
    *various = f.various_artists;
    *title = f.title;
    None
}

fn parse_nullable_uuid(s: &NullString) -> Option<Uuid> {
    if !s.valid || s.string.trim().is_empty() {
        return None;
    }
    Some(s.string.to_lowercase())
}

/// Stands in for catalog.BuildImageList.
fn build_image_list(id: Option<Uuid>) -> Vec<String> {
    match id {
        None => Vec::new(),
        Some(id) => vec![format!("small/{id}"), format!("large/{id}")],
    }
}

/// `fmt.Errorf("<prefix>: %w", err)`
fn wrap(prefix: &str, e: &go::Error) -> go::Error {
    let inner = e.as_ref().map(|e| e.to_string()).unwrap_or_else(|| "%!w(<nil>)".to_string());
    Some(Rc::new(io::Error::other(format!("{prefix}: {inner}"))))
}

impl<'a> Sqlite<'a> {
    fn artists_for_release(&self, id: i32) -> (Vec<String>, go::Error) {
        let (rows, err) = sql::db_query(
            Some(self.db),
            "SELECT a.name FROM artist_releases ar JOIN artists a ON a.id = ar.artist_id WHERE ar.release_id = ?",
            &[Value::from(id as i64)],
        );
        if err.is_some() {
            return (Vec::new(), wrap("artistsForRelease", &err));
        }
        // defer rows.Close()
        let rows = DeferOwn::new(rows, |r| {
            let _ = sql::close_rows(r);
        });
        let r = rows.as_ref().expect("query succeeded");
        let mut out = Vec::new();
        while sql::next(Some(r)) {
            let mut n: i64 = 0;
            let err = sql::scan_int(Some(r), &mut n);
            if err.is_some() {
                return (Vec::new(), err);
            }
            out.push(format!("artist-{id}-{n}"));
        }
        (out, sql::rows_err(Some(r)))
    }

    fn albums_without_images(&self, from: i32, mode: &str) -> (Vec<Album>, go::Error) {
        let (rows, err) = sql::db_query(
            Some(self.db),
            "SELECT id, musicbrainz_id, image, image_source, various_artists, title FROM releases_with_title WHERE image IS NULL AND id > ? ORDER BY id ASC LIMIT 20",
            &[Value::from(from as i64)],
        );
        if err.is_some() {
            return (Vec::new(), wrap("AlbumsWithoutImages", &err));
        }
        struct AlbumRow {
            album: Album,
            various_artists: i64,
        }
        let mut raw: Vec<AlbumRow> = Vec::new();
        while sql::next(rows.as_ref()) {
            let mut r = AlbumRow { album: Album::default(), various_artists: 0 };
            let mut mbz_id = NullString::default();
            let mut image = NullString::default();
            let mut image_src = NullString::default();
            let err = scan_album(
                rows.as_ref().expect("query succeeded"),
                &mut r.album.id,
                &mut mbz_id,
                &mut image,
                &mut image_src,
                &mut r.various_artists,
                &mut r.album.title,
                mode,
            );
            if err.is_some() {
                let _ = sql::close_rows(rows);
                return (Vec::new(), err);
            }
            r.album.mbz_id = parse_nullable_uuid(&mbz_id);
            r.album.image = build_image_list(parse_nullable_uuid(&image));
            raw.push(r);
        }
        // Go calls rows.Err() after rows.Close(); Err reports what the rows recorded before the
        // close, and nothing changes it afterwards, so it is read here and the rows are moved
        // into the close, which keeps every later use of them from compiling.
        let rows_err_after_close = sql::rows_err(rows.as_ref());
        let err = sql::close_rows(rows);
        if err.is_some() {
            return (Vec::new(), err);
        }
        if rows_err_after_close.is_some() {
            return (Vec::new(), rows_err_after_close);
        }
        let mut albums = Vec::new();
        for r in &raw {
            let mut a = r.album.clone();
            a.various_artists = r.various_artists == 1;
            let (artists, err) = self.artists_for_release(a.id);
            a.artists = artists;
            if err.is_some() {
                return (Vec::new(), err);
            }
            albums.push(a);
        }
        (albums, rows_err_after_close)
    }
}

fn main() {
    go::main(|| {
        let args = go::args();
        if args.len() < 2 {
            go::panic("pass input file path".to_string());
        }
        let mode = if args.len() > 2 { args[2].clone() } else { String::new() };
        let (db, err) = sql::open("fakedb", "");
        if err.is_some() {
            println!("open failed");
            std::process::exit(1);
        }
        // defer db.Close()
        let db = DeferOwn::new(db, |d| {
            let _ = sql::close_db(d);
        });
        let s = Sqlite { db: db.as_ref().expect("sql.Open succeeded") };
        let (albums, err) = s.albums_without_images(0, &mode);
        println!("albums {} err {}", albums.len(), err.is_some());
        for a in &albums {
            let mbz = match &a.mbz_id {
                Some(m) => m.clone(),
                None => "<nil>".to_string(),
            };
            println!("{} {} {} {} {} {}", a.id, a.title, mbz, a.various_artists, a.artists.join("+"), a.image.len());
        }
        println!("returned");
    });
}
