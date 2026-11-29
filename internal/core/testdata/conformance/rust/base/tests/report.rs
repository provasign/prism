use geo::*;

#[test]
fn total_adds() {
    assert!(total(&Circle, &Square) > 0.0);
    helper();
}
