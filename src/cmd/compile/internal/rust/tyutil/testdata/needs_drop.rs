// needs_drop of 60+ types; expected output: needs_drop.out (real rustc).
#![allow(dead_code)]
use std::cell::{Cell, UnsafeCell};
use std::marker::PhantomData;
use std::mem::{needs_drop, ManuallyDrop, MaybeUninit};
use std::pin::Pin;
use std::rc::Rc;
use std::sync::Arc;

struct Empty;
struct Plain { a: u8, b: (u32, char) }
struct WithString { s: String }
struct HasDrop;
impl Drop for HasDrop { fn drop(&mut self) {} }
struct Gen<T> { t: T }
struct GenDrop<T> { t: T }
impl<T> Drop for GenDrop<T> { fn drop(&mut self) {} }
struct Phantom<T> { p: PhantomData<T> }
union U { a: u8, b: ManuallyDrop<String> }
enum E1 { A, B(u8) }
enum E2 { A, B(String) }
enum Never {}
struct Nested { g: Gen<Gen<WithString>> }
struct Rec { next: Option<Box<Rec>> }
#[derive(Clone, Copy)]
struct CopyS { x: u8 }
struct Arr0 { a: [String; 0] }
struct Tail<T: ?Sized> { a: u8, t: T }
trait Tr {}
struct Pair<A, B> { a: A, b: B }
enum Either<A, B> { L(A), R(B) }

fn main() {
    println!("u8 {}", needs_drop::<u8>());
    println!("bool {}", needs_drop::<bool>());
    println!("char {}", needs_drop::<char>());
    println!("f64 {}", needs_drop::<f64>());
    println!("() {}", needs_drop::<()>());
    println!("(u8, u32) {}", needs_drop::<(u8, u32)>());
    println!("&String {}", needs_drop::<&String>());
    println!("&mut String {}", needs_drop::<&mut String>());
    println!("*const String {}", needs_drop::<*const String>());
    println!("*mut HasDrop {}", needs_drop::<*mut HasDrop>());
    println!("String {}", needs_drop::<String>());
    println!("Vec<u8> {}", needs_drop::<Vec<u8>>());
    println!("Vec<String> {}", needs_drop::<Vec<String>>());
    println!("Box<u8> {}", needs_drop::<Box<u8>>());
    println!("Box<dyn Tr> {}", needs_drop::<Box<dyn Tr>>());
    println!("Box<[u8]> {}", needs_drop::<Box<[u8]>>());
    println!("Option<u8> {}", needs_drop::<Option<u8>>());
    println!("Option<String> {}", needs_drop::<Option<String>>());
    println!("Option<Box<u8>> {}", needs_drop::<Option<Box<u8>>>());
    println!("Option<&String> {}", needs_drop::<Option<&String>>());
    println!("Option<Option<String>> {}", needs_drop::<Option<Option<String>>>());
    println!("Option<Never> {}", needs_drop::<Option<Never>>());
    println!("Result<u8, u8> {}", needs_drop::<Result<u8, u8>>());
    println!("Result<u8, String> {}", needs_drop::<Result<u8, String>>());
    println!("[u8; 4] {}", needs_drop::<[u8; 4]>());
    println!("[String; 0] {}", needs_drop::<[String; 0]>());
    println!("[String; 3] {}", needs_drop::<[String; 3]>());
    println!("[HasDrop; 0] {}", needs_drop::<[HasDrop; 0]>());
    println!("[Gen<u8>; 2] {}", needs_drop::<[Gen<u8>; 2]>());
    println!("&[String] {}", needs_drop::<&[String]>());
    println!("(u8, String) {}", needs_drop::<(u8, String)>());
    println!("(u8, HasDrop, u8) {}", needs_drop::<(u8, HasDrop, u8)>());
    println!("(Never, String) {}", needs_drop::<(Never, String)>());
    println!("ManuallyDrop<String> {}", needs_drop::<ManuallyDrop<String>>());
    println!("MaybeUninit<String> {}", needs_drop::<MaybeUninit<String>>());
    println!("PhantomData<String> {}", needs_drop::<PhantomData<String>>());
    println!("Cell<u8> {}", needs_drop::<Cell<u8>>());
    println!("Cell<String> {}", needs_drop::<Cell<String>>());
    println!("UnsafeCell<String> {}", needs_drop::<UnsafeCell<String>>());
    println!("UnsafeCell<u8> {}", needs_drop::<UnsafeCell<u8>>());
    println!("Rc<u8> {}", needs_drop::<Rc<u8>>());
    println!("Arc<u8> {}", needs_drop::<Arc<u8>>());
    println!("Pin<Box<u8>> {}", needs_drop::<Pin<Box<u8>>>());
    println!("Pin<&mut String> {}", needs_drop::<Pin<&mut String>>());
    println!("Empty {}", needs_drop::<Empty>());
    println!("Plain {}", needs_drop::<Plain>());
    println!("WithString {}", needs_drop::<WithString>());
    println!("HasDrop {}", needs_drop::<HasDrop>());
    println!("Gen<u8> {}", needs_drop::<Gen<u8>>());
    println!("Gen<String> {}", needs_drop::<Gen<String>>());
    println!("Gen<HasDrop> {}", needs_drop::<Gen<HasDrop>>());
    println!("Gen<Box<u8>> {}", needs_drop::<Gen<Box<u8>>>());
    println!("Gen<[HasDrop; 0]> {}", needs_drop::<Gen<[HasDrop; 0]>>());
    println!("Gen<PhantomData<HasDrop>> {}", needs_drop::<Gen<PhantomData<HasDrop>>>());
    println!("GenDrop<u8> {}", needs_drop::<GenDrop<u8>>());
    println!("Phantom<String> {}", needs_drop::<Phantom<String>>());
    println!("U {}", needs_drop::<U>());
    println!("E1 {}", needs_drop::<E1>());
    println!("E2 {}", needs_drop::<E2>());
    println!("Never {}", needs_drop::<Never>());
    println!("Nested {}", needs_drop::<Nested>());
    println!("Rec {}", needs_drop::<Rec>());
    println!("CopyS {}", needs_drop::<CopyS>());
    println!("Arr0 {}", needs_drop::<Arr0>());
    println!("Tail<u8> {}", needs_drop::<Tail<u8>>());
    println!("Tail<String> {}", needs_drop::<Tail<String>>());
    println!("fn(String) {}", needs_drop::<fn(String)>());
    println!("fn() -> String {}", needs_drop::<fn() -> String>());
    println!("Pair<u8, CopyS> {}", needs_drop::<Pair<u8, CopyS>>());
    println!("Pair<u8, Vec<u8>> {}", needs_drop::<Pair<u8, Vec<u8>>>());
    println!("Either<u8, Empty> {}", needs_drop::<Either<u8, Empty>>());
    println!("Either<u8, Rc<u8>> {}", needs_drop::<Either<u8, Rc<u8>>>());
}
