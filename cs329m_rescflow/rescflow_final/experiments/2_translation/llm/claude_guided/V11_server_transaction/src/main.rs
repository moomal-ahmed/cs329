// Translation of V11_server_transaction (go-goyave Server.Transaction over a GORM stand-in).
//
// RescFlow plans:
// - `tx`: category A, OWNERSHIP_RETURN — `Begin` returns a new handle that owns the
//   transaction; the handle is stored in the server, and the rollback closure ends it.
// - `db`: category A, OWNED_GUARD — `defer db.Close()` is a `DeferOwn` guard at main scope.

use rescflow_rt::sql::{self, Db, Tx, Value};
use rescflow_rt::{go, Defer, DeferOwn};
use std::cell::RefCell;
use std::io;
use std::rc::Rc;

/// The `*sql.Tx` a gormDB carries. Go copies the pointer between handles (Exec returns a new
/// handle with the same tx), so it is shared; `Rollback` moves the transaction out, and a
/// later use finds `None`, which `rescflow_rt::sql` treats as `ErrTxDone`, as Go does.
type TxRef = Rc<RefCell<Option<Tx>>>;

/// A tiny stand-in for `*gorm.DB`.
struct GormDb<'a> {
    sql_db: &'a Db,
    tx: Option<TxRef>,
    error: go::Error,
}

fn err_invalid_transaction() -> go::Error {
    Some(Rc::new(io::Error::other("invalid transaction")))
}

impl<'a> GormDb<'a> {
    fn begin(&self) -> Rc<GormDb<'a>> {
        let (tx, err) = sql::begin(Some(self.sql_db));
        Rc::new(GormDb {
            sql_db: self.sql_db,
            tx: tx.map(|t| Rc::new(RefCell::new(Some(t)))),
            error: err,
        })
    }

    fn rollback(&self) -> Rc<GormDb<'a>> {
        match &self.tx {
            None => Rc::new(GormDb { sql_db: self.sql_db, tx: None, error: err_invalid_transaction() }),
            Some(t) => {
                let taken = t.borrow_mut().take();
                Rc::new(GormDb { sql_db: self.sql_db, tx: None, error: sql::rollback(taken) })
            }
        }
    }
}

fn gorm_exec<'a>(db: &Rc<GormDb<'a>>, query: &str, args: &[Value]) -> Rc<GormDb<'a>> {
    if db.error.is_some() {
        return db.clone();
    }
    let err = match &db.tx {
        Some(t) => sql::exec(t.borrow().as_ref(), query, args).1,
        None => sql::db_exec(Some(db.sql_db), query, args).1,
    };
    Rc::new(GormDb { sql_db: db.sql_db, tx: db.tx.clone(), error: err })
}

struct Server<'a> {
    db: RefCell<Option<Rc<GormDb<'a>>>>,
}

fn err_text(e: &go::Error) -> String {
    e.as_ref().map(|e| e.to_string()).unwrap_or_default()
}

impl<'a> Server<'a> {
    /// Returns the rollback function, which ends the transaction and restores the original DB.
    fn transaction<'s>(&'s self) -> Box<dyn FnOnce() + 's> {
        let og_db = match self.db.borrow().clone() {
            None => go::panic("no database connection".to_string()),
            Some(d) => d,
        };
        let new_db = og_db.begin();
        *self.db.borrow_mut() = Some(new_db);
        Box::new(move || {
            let cur = self.db.borrow().clone().expect("s.db is set by Transaction");
            let err = cur.rollback().error.clone();
            *self.db.borrow_mut() = Some(og_db);
            if err.is_some() {
                go::panic(err_text(&err));
            }
        })
    }
}

fn cur_db<'a>(s: &Server<'a>) -> Rc<GormDb<'a>> {
    match s.db.borrow().clone() {
        Some(d) => d,
        None => go::panic("runtime error: invalid memory address or nil pointer dereference".to_string()),
    }
}

/// Mimics a test that wraps its database work in `s.Transaction()`.
fn test_case(s: &Server) {
    let rollback = s.transaction();
    let _rollback = Defer::new(rollback);
    println!("in transaction {}", cur_db(s).tx.is_some());
    let res = gorm_exec(&cur_db(s), "INSERT INTO users (name) VALUES (?)", &[Value::from("alice")]);
    println!("insert err {}", res.error.is_some());
    let res = gorm_exec(&cur_db(s), "UPDATE users SET name = ? WHERE id = ?", &[Value::from("bob"), Value::from(1i64)]);
    println!("update err {}", res.error.is_some());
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
        let s = Server {
            db: RefCell::new(Some(Rc::new(GormDb { sql_db: db.as_ref().expect("sql.Open succeeded"), tx: None, error: None }))),
        };
        if mode == "nodb" {
            *s.db.borrow_mut() = None;
        }
        test_case(&s);
        let restored = match s.db.borrow().as_ref() {
            Some(d) => d.tx.is_none(),
            None => false,
        };
        println!("restored {}", restored);
        println!("returned");
    });
}
