#[test]
fn first() { assert_eq!(1 + 1, 2); }

#[test]
fn second() { let v = vec![1, 2, 3]; assert_eq!(v.len(), 3); }

#[test]
#[should_panic(expected = "index out of bounds")]
fn third() { let v: Vec<u8> = Vec::new(); let _ = v[1]; }
