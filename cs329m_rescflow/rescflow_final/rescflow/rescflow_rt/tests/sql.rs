//! database/sql semantics of rescflow_rt::sql that the generated code relies on.
use rescflow_rt::{sql, DeferOwn};

#[test]
fn rollback_after_commit_is_tx_done_and_silent() {
    let (db, err) = sql::open("fakedb", "");
    assert!(err.is_none());
    let (tx, err) = sql::begin(db.as_ref());
    assert!(err.is_none() && tx.is_some());
    // the generated shape: the guard owns the transaction, Commit moves it out
    let mut g = DeferOwn::new(tx, |t| {
        let e = sql::rollback(t);
        assert_eq!(e.unwrap().to_string(), "sql: transaction has already been committed or rolled back");
    });
    assert!(sql::commit((*g).take()).is_none());
}

#[test]
fn guard_rolls_back_an_unfinished_transaction() {
    let (db, _) = sql::open("fakedb", "");
    let (tx, _) = sql::begin(db.as_ref());
    let rolled = std::cell::Cell::new(false);
    {
        let _g = DeferOwn::new(tx, |t| {
            rolled.set(t.is_some());
            assert!(sql::rollback(t).is_none());
        });
        // early return path: no Commit
    }
    assert!(rolled.get());
}

#[test]
fn exec_on_ended_transaction_fails_like_go() {
    let (_, e) = sql::exec(None, "SELECT 1", &[]);
    assert!(e.is_some());
    assert!(sql::commit(None).is_some());
}

#[test]
fn unknown_driver_is_an_error() {
    let (db, e) = sql::open("postgres", "");
    assert!(db.is_none() && e.is_some());
}
