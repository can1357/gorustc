// Differential layout test input: every item with #[rustc_dump_layout(debug)]
// is laid out by rustc (expected output in layouts.expected) and by the Go
// test, which parses this file (and prelude.rs) with a mini parser.
#![feature(rustc_attrs, never_type, pattern_types, pattern_type_macro, repr_simd, extern_types, transparent_unions)]
#![allow(dead_code, internal_features)]
use std::borrow::Cow;
use std::cell::{Cell, RefCell, UnsafeCell};
use std::cmp::Ordering;
use std::mem::{ManuallyDrop, MaybeUninit};
use std::marker::PhantomData;
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr};
use std::num::{NonZeroI32, NonZeroI8, NonZeroU128, NonZeroU16, NonZeroU32, NonZeroU64, NonZeroU8, NonZeroUsize};
use std::pat::pattern_type;
use std::ptr::NonNull;
use std::rc::Rc;
use std::sync::Arc;
use std::time::Duration;

trait Tr {}
unsafe extern "C" { type Opaque; }
enum Void {}

#[rustc_dump_layout(debug)]
type T001 = bool;
#[rustc_dump_layout(debug)]
type T002 = char;
#[rustc_dump_layout(debug)]
type T003 = i8;
#[rustc_dump_layout(debug)]
type T004 = i16;
#[rustc_dump_layout(debug)]
type T005 = i32;
#[rustc_dump_layout(debug)]
type T006 = i64;
#[rustc_dump_layout(debug)]
type T007 = i128;
#[rustc_dump_layout(debug)]
type T008 = isize;
#[rustc_dump_layout(debug)]
type T009 = u8;
#[rustc_dump_layout(debug)]
type T010 = u16;
#[rustc_dump_layout(debug)]
type T011 = u32;
#[rustc_dump_layout(debug)]
type T012 = u64;
#[rustc_dump_layout(debug)]
type T013 = u128;
#[rustc_dump_layout(debug)]
type T014 = usize;
#[rustc_dump_layout(debug)]
type T015 = f32;
#[rustc_dump_layout(debug)]
type T016 = f64;
#[rustc_dump_layout(debug)]
type T017 = ();
#[rustc_dump_layout(debug)]
type T018 = !;
#[rustc_dump_layout(debug)]
type T019 = str;
#[rustc_dump_layout(debug)]
type T020 = [u8];
#[rustc_dump_layout(debug)]
type T021 = [u64];
#[rustc_dump_layout(debug)]
type T022 = dyn Tr;
#[rustc_dump_layout(debug)]
type T023 = Opaque;
#[rustc_dump_layout(debug)]
type T024 = [u16; 0];
#[rustc_dump_layout(debug)]
type T025 = [u32; 7];
#[rustc_dump_layout(debug)]
type T026 = [bool; 3];
#[rustc_dump_layout(debug)]
type T027 = [char; 2];
#[rustc_dump_layout(debug)]
type T028 = [(u8, u16); 3];
#[rustc_dump_layout(debug)]
type T029 = [!; 0];
#[rustc_dump_layout(debug)]
type T030 = [!; 2];
#[rustc_dump_layout(debug)]
type T031 = [Option<bool>; 4];
#[rustc_dump_layout(debug)]
type T032 = [[u8; 3]; 5];
#[rustc_dump_layout(debug)]
type T033 = &'static u8;
#[rustc_dump_layout(debug)]
type T034 = &'static mut u32;
#[rustc_dump_layout(debug)]
type T035 = *const u8;
#[rustc_dump_layout(debug)]
type T036 = *mut ();
#[rustc_dump_layout(debug)]
type T037 = &'static str;
#[rustc_dump_layout(debug)]
type T038 = &'static [u32];
#[rustc_dump_layout(debug)]
type T039 = *const [u8];
#[rustc_dump_layout(debug)]
type T040 = &'static dyn Tr;
#[rustc_dump_layout(debug)]
type T041 = *const dyn Tr;
#[rustc_dump_layout(debug)]
type T042 = &'static mut (dyn Tr + Send);
#[rustc_dump_layout(debug)]
type T043 = &'static Opaque;
#[rustc_dump_layout(debug)]
type T044 = *mut Opaque;
#[rustc_dump_layout(debug)]
type T045 = Box<u8>;
#[rustc_dump_layout(debug)]
type T046 = Box<[u8]>;
#[rustc_dump_layout(debug)]
type T047 = Box<dyn Tr>;
#[rustc_dump_layout(debug)]
type T048 = Box<str>;
#[rustc_dump_layout(debug)]
type T049 = Box<()>;
#[rustc_dump_layout(debug)]
type T050 = fn();
#[rustc_dump_layout(debug)]
type T051 = fn(u8) -> u32;
#[rustc_dump_layout(debug)]
type T052 = extern "C" fn(i32);
#[rustc_dump_layout(debug)]
type T053 = unsafe fn();
#[rustc_dump_layout(debug)]
type T054 = &'static &'static u8;
#[rustc_dump_layout(debug)]
type T055 = &'static !;
#[rustc_dump_layout(debug)]
type T056 = *const !;
#[rustc_dump_layout(debug)]
type T057 = &'static [u8; 3];
#[rustc_dump_layout(debug)]
type T058 = Box<Box<u64>>;
#[rustc_dump_layout(debug)]
type T059 = Option<bool>;
#[rustc_dump_layout(debug)]
type T060 = Option<Option<bool>>;
#[rustc_dump_layout(debug)]
type T061 = Option<Option<Option<bool>>>;
#[rustc_dump_layout(debug)]
type T062 = Option<&'static u8>;
#[rustc_dump_layout(debug)]
type T063 = Option<&'static [u8]>;
#[rustc_dump_layout(debug)]
type T064 = Option<&'static str>;
#[rustc_dump_layout(debug)]
type T065 = Option<Box<dyn Tr>>;
#[rustc_dump_layout(debug)]
type T066 = Option<Box<u32>>;
#[rustc_dump_layout(debug)]
type T067 = Option<NonZeroU32>;
#[rustc_dump_layout(debug)]
type T068 = Option<NonZeroU8>;
#[rustc_dump_layout(debug)]
type T069 = Option<NonZeroU64>;
#[rustc_dump_layout(debug)]
type T070 = Option<NonZeroU128>;
#[rustc_dump_layout(debug)]
type T071 = Option<NonZeroI32>;
#[rustc_dump_layout(debug)]
type T072 = Option<NonZeroI8>;
#[rustc_dump_layout(debug)]
type T073 = Option<NonZeroUsize>;
#[rustc_dump_layout(debug)]
type T074 = Option<char>;
#[rustc_dump_layout(debug)]
type T075 = Option<Option<char>>;
#[rustc_dump_layout(debug)]
type T076 = Option<u8>;
#[rustc_dump_layout(debug)]
type T077 = Option<u32>;
#[rustc_dump_layout(debug)]
type T078 = Option<u64>;
#[rustc_dump_layout(debug)]
type T079 = Option<u128>;
#[rustc_dump_layout(debug)]
type T080 = Option<i128>;
#[rustc_dump_layout(debug)]
type T081 = Option<f64>;
#[rustc_dump_layout(debug)]
type T082 = Option<()>;
#[rustc_dump_layout(debug)]
type T083 = Option<!>;
#[rustc_dump_layout(debug)]
type T084 = Option<Void>;
#[rustc_dump_layout(debug)]
type T085 = Result<u32, ()>;
#[rustc_dump_layout(debug)]
type T086 = Result<(), ()>;
#[rustc_dump_layout(debug)]
type T087 = Result<u8, u8>;
#[rustc_dump_layout(debug)]
type T088 = Result<u32, Void>;
#[rustc_dump_layout(debug)]
type T089 = Result<Void, u64>;
#[rustc_dump_layout(debug)]
type T090 = Result<!, !>;
#[rustc_dump_layout(debug)]
type T091 = Result<&'static u8, ()>;
#[rustc_dump_layout(debug)]
type T092 = Result<u64, u32>;
#[rustc_dump_layout(debug)]
type T093 = Result<(u8, bool), char>;
#[rustc_dump_layout(debug)]
type T094 = Result<NonZeroU32, u8>;
#[rustc_dump_layout(debug)]
type T095 = Result<Box<u8>, u32>;
#[rustc_dump_layout(debug)]
type T096 = Result<bool, bool>;
#[rustc_dump_layout(debug)]
type T097 = Option<fn()>;
#[rustc_dump_layout(debug)]
type T098 = Option<NonNull<u8>>;
#[rustc_dump_layout(debug)]
type T099 = Option<(u8, bool)>;
#[rustc_dump_layout(debug)]
type T100 = Option<(bool, u32)>;
#[rustc_dump_layout(debug)]
type T101 = Option<(u32, char)>;
#[rustc_dump_layout(debug)]
type T102 = Option<[bool; 2]>;
#[rustc_dump_layout(debug)]
type T103 = Option<Ordering>;
#[rustc_dump_layout(debug)]
type T104 = Option<Option<Ordering>>;
#[rustc_dump_layout(debug)]
type T105 = Option<(&'static u8, &'static u16)>;
#[rustc_dump_layout(debug)]
type T106 = Option<Result<bool, ()>>;
#[rustc_dump_layout(debug)]
type T107 = Result<Option<bool>, Ordering>;
#[rustc_dump_layout(debug)]
type T108 = Option<(u64, &'static u8)>;
#[rustc_dump_layout(debug)]
type T109 = Option<(u16, char, u8)>;
#[rustc_dump_layout(debug)]
type T110 = Option<Option<(u8, bool)>>;
#[rustc_dump_layout(debug)]
type T111 = (Option<bool>, u8);
#[rustc_dump_layout(debug)]
type T112 = Option<[u8; 0]>;
#[rustc_dump_layout(debug)]
type T113 = Option<PhantomData<u8>>;
#[rustc_dump_layout(debug)]
type T114 = String;
#[rustc_dump_layout(debug)]
type T115 = Vec<u8>;
#[rustc_dump_layout(debug)]
type T116 = Vec<u64>;
#[rustc_dump_layout(debug)]
type T117 = Vec<String>;
#[rustc_dump_layout(debug)]
type T118 = Rc<u8>;
#[rustc_dump_layout(debug)]
type T119 = Rc<str>;
#[rustc_dump_layout(debug)]
type T120 = Rc<[u32]>;
#[rustc_dump_layout(debug)]
type T121 = Arc<u64>;
#[rustc_dump_layout(debug)]
type T122 = RefCell<u32>;
#[rustc_dump_layout(debug)]
type T123 = RefCell<Vec<u8>>;
#[rustc_dump_layout(debug)]
type T124 = Cell<bool>;
#[rustc_dump_layout(debug)]
type T125 = UnsafeCell<bool>;
#[rustc_dump_layout(debug)]
type T126 = Option<UnsafeCell<bool>>;
#[rustc_dump_layout(debug)]
type T127 = Option<Cell<NonZeroU32>>;
#[rustc_dump_layout(debug)]
type T128 = Duration;
#[rustc_dump_layout(debug)]
type T129 = Option<Duration>;
#[rustc_dump_layout(debug)]
type T130 = Ordering;
#[rustc_dump_layout(debug)]
type T131 = IpAddr;
#[rustc_dump_layout(debug)]
type T132 = Ipv4Addr;
#[rustc_dump_layout(debug)]
type T133 = Ipv6Addr;
#[rustc_dump_layout(debug)]
type T134 = Option<String>;
#[rustc_dump_layout(debug)]
type T135 = Option<Vec<u8>>;
#[rustc_dump_layout(debug)]
type T136 = Cow<'static, str>;
#[rustc_dump_layout(debug)]
type T137 = Option<Cow<'static, str>>;
#[rustc_dump_layout(debug)]
type T138 = Result<String, Duration>;
#[rustc_dump_layout(debug)]
type T139 = ManuallyDrop<bool>;
#[rustc_dump_layout(debug)]
type T140 = MaybeUninit<bool>;
#[rustc_dump_layout(debug)]
type T141 = MaybeUninit<u64>;
#[rustc_dump_layout(debug)]
type T142 = Option<ManuallyDrop<&'static u8>>;
#[rustc_dump_layout(debug)]
type T143 = Option<MaybeUninit<u8>>;
#[rustc_dump_layout(debug)]
type T144 = Option<Rc<u8>>;
#[rustc_dump_layout(debug)]
type T145 = (String, u8);
#[rustc_dump_layout(debug)]
type T146 = Option<Option<Vec<u8>>>;
#[rustc_dump_layout(debug)]
type T147 = Result<Vec<u8>, String>;
#[rustc_dump_layout(debug)]
type T148 = pattern_type!(u32 is 1..=10);
#[rustc_dump_layout(debug)]
type T149 = pattern_type!(i8 is -5..=5);
#[rustc_dump_layout(debug)]
type T150 = Option<pattern_type!(u8 is 0..=254)>;
#[rustc_dump_layout(debug)]
type T151 = Option<pattern_type!(i32 is -3..=3)>;
#[rustc_dump_layout(debug)]
type T152 = Option<Option<pattern_type!(u16 is 10..=20)>>;
#[rustc_dump_layout(debug)]
struct S001(f64, PhantomData<u64>);
#[rustc_dump_layout(debug)]
struct S002 { f0: bool, f1: u16, f2: NonZeroU16, f3: [u16; 3] }
#[rustc_dump_layout(debug)]
struct S003 { f0: char, f1: &'static [u8], f2: u8 }
#[rustc_dump_layout(debug)]
struct S004 { f0: [u32; 0], f1: u128 }
#[rustc_dump_layout(debug)]
struct S005 { f0: (u8, bool), f1: NonZeroU16 }
#[rustc_dump_layout(debug)]
struct S006(Option<bool>, u32, &'static [u8], f64, Option<char>, u8);
#[rustc_dump_layout(debug)]
struct S007 { f0: (u32, u8), f1: Option<char>, f2: u16, f3: (u8, bool), f4: Option<char>, f5: () }
#[rustc_dump_layout(debug)]
struct S008 { f0: (u8, bool), f1: [u32; 0] }
#[rustc_dump_layout(debug)]
struct S009 { f0: u16, f1: u8, f2: (u32, u8), f3: f64, f4: Option<bool> }
#[rustc_dump_layout(debug)]
struct S010 { f0: [u32; 0], f1: &'static [u8] }
#[rustc_dump_layout(debug)]
struct S011([u16; 3], (u32, u8), u8, Option<char>, char, (u32, u8));
#[rustc_dump_layout(debug)]
struct S012 { f0: Option<u8>, f1: [u32; 0] }
#[rustc_dump_layout(debug)]
struct S013 { f0: (u8, bool), f1: Option<char>, f2: Option<char>, f3: u16, f4: u8 }
#[rustc_dump_layout(debug)]
struct S014 { f0: bool, f1: f64, f2: &'static u8, f3: (u32, u8), f4: PhantomData<u64>, f5: u32 }
#[rustc_dump_layout(debug)]
struct S015 { f0: [u8; 3], f1: [u8; 3], f2: [u8; 3], f3: u8, f4: PhantomData<u64> }
#[rustc_dump_layout(debug)]
struct S016([u8; 3], &'static u8);
#[rustc_dump_layout(debug)]
struct S017 { f0: u128, f1: char, f2: u8, f3: i64, f4: (), f5: PhantomData<u64> }
#[rustc_dump_layout(debug)]
struct S018 { f0: [u32; 0], f1: bool, f2: f64, f3: char }
#[rustc_dump_layout(debug)]
struct S019 { f0: (u8, bool), f1: char, f2: [u16; 3], f3: PhantomData<u64>, f4: u64 }
#[rustc_dump_layout(debug)]
struct S020 { f0: [u8; 3], f1: char, f2: &'static [u8], f3: u8, f4: bool }
#[rustc_dump_layout(debug)]
struct S021(&'static [u8], (u8, bool), &'static [u8], (u8, bool));
#[rustc_dump_layout(debug)]
struct S022 { f0: u16, f1: (), f2: &'static u8, f3: i64, f4: (u32, u8), f5: Option<char> }
#[rustc_dump_layout(debug)]
struct S023 { f0: bool, f1: [u16; 3], f2: u8, f3: Option<u8> }
#[rustc_dump_layout(debug)]
struct S024 { f0: Option<bool>, f1: NonZeroU16, f2: Option<bool>, f3: &'static u8, f4: bool }
#[rustc_dump_layout(debug)]
struct S025 { f0: &'static [u8], f1: &'static u8, f2: Option<char> }
#[rustc_dump_layout(debug)]
struct S026([u16; 3], PhantomData<u64>, bool, u128, [u8; 3]);
#[rustc_dump_layout(debug)]
struct S027 { f0: bool, f1: f64, f2: [u32; 0], f3: NonZeroU16, f4: u64 }
#[rustc_dump_layout(debug)]
struct S028 { f0: u16, f1: [u8; 3], f2: &'static [u8] }
#[rustc_dump_layout(debug)]
struct S029 { f0: [u16; 3], f1: (u32, u8), f2: &'static [u8], f3: PhantomData<u64>, f4: () }
#[rustc_dump_layout(debug)]
struct S030 { f0: (u32, u8), f1: &'static u8, f2: [u8; 3], f3: [u16; 3], f4: (u32, u8), f5: [u16; 3] }
#[rustc_dump_layout(debug)]
struct S031(Option<char>, [u8; 3], (), [u16; 3]);
#[rustc_dump_layout(debug)]
struct S032 { f0: &'static u8, f1: &'static [u8], f2: f64, f3: (u32, u8), f4: u128, f5: u8 }
#[rustc_dump_layout(debug)]
struct S033 { f0: u128, f1: u128 }
#[rustc_dump_layout(debug)]
struct S034 { f0: &'static u8, f1: (), f2: bool, f3: [u8; 3], f4: [u8; 3] }
#[rustc_dump_layout(debug)]
struct S035 { f0: u128, f1: Option<u8>, f2: f64, f3: Option<char>, f4: &'static [u8] }
#[rustc_dump_layout(debug)]
struct S036(f64, (), Option<char>, NonZeroU16, bool);
#[rustc_dump_layout(debug)]
struct S037 { f0: Option<char>, f1: bool }
#[rustc_dump_layout(debug)]
struct S038 { f0: [u16; 3], f1: u8, f2: () }
#[rustc_dump_layout(debug)]
struct S039 { f0: (u32, u8), f1: u8, f2: [u32; 0] }
#[rustc_dump_layout(debug)]
struct S040 { f0: &'static [u8], f1: f64, f2: (u32, u8), f3: u128, f4: () }
#[rustc_dump_layout(debug)]
struct S041(NonZeroU16, Option<char>);
#[rustc_dump_layout(debug)]
struct S042 { f0: u16, f1: Option<u8>, f2: (), f3: (u8, bool), f4: u64, f5: [u8; 3] }
#[rustc_dump_layout(debug)]
struct S043 { f0: char, f1: Option<bool>, f2: u8 }
#[rustc_dump_layout(debug)]
struct S044 { f0: i64, f1: NonZeroU16, f2: bool }
#[rustc_dump_layout(debug)]
struct S045 { f0: u128, f1: Option<char>, f2: (u8, bool), f3: NonZeroU16, f4: NonZeroU16 }
#[rustc_dump_layout(debug)]
struct S046(u16, char, i64, NonZeroU16, i64, [u8; 3]);
#[rustc_dump_layout(debug)]
struct S047 { f0: u128, f1: (), f2: u32, f3: i64, f4: (u32, u8) }
#[rustc_dump_layout(debug)]
struct S048 { f0: u8, f1: u32 }
#[rustc_dump_layout(debug)]
struct S049 { f0: u64, f1: [u8; 3] }
#[rustc_dump_layout(debug)]
struct S050 { f0: Option<char>, f1: u64, f2: &'static [u8], f3: Option<bool>, f4: NonZeroU16, f5: Option<char> }
#[rustc_dump_layout(debug)]
struct S051(NonZeroU16, u128);
#[rustc_dump_layout(debug)]
struct S052 { f0: &'static u8, f1: &'static u8, f2: u16, f3: u8 }
#[rustc_dump_layout(debug)]
struct S053 { f0: f64, f1: &'static u8, f2: Option<char>, f3: NonZeroU16, f4: Option<u8> }
#[rustc_dump_layout(debug)]
struct S054 { f0: &'static [u8], f1: Option<u8>, f2: Option<char> }
#[rustc_dump_layout(debug)]
struct S055 { f0: [u32; 0], f1: char, f2: u8 }
#[rustc_dump_layout(debug)]
struct S056([u32; 0], [u32; 0], u128);
#[rustc_dump_layout(debug)]
struct S057 { f0: u32, f1: u32 }
#[rustc_dump_layout(debug)]
struct S058 { f0: f64, f1: PhantomData<u64>, f2: (u8, bool) }
#[rustc_dump_layout(debug)]
struct S059 { f0: Option<bool>, f1: [u16; 3] }
#[rustc_dump_layout(debug)]
struct S060 { f0: u64, f1: Option<u8> }
#[rustc_dump_layout(debug)]
struct S061((), u8, i64);
#[rustc_dump_layout(debug)]
struct S062 { f0: u64, f1: Option<char>, f2: Option<char>, f3: (), f4: (u8, bool) }
#[rustc_dump_layout(debug)]
struct S063 { f0: [u8; 3], f1: (), f2: (u32, u8), f3: u128, f4: PhantomData<u64> }
#[rustc_dump_layout(debug)]
struct S064 { f0: &'static [u8], f1: (u8, bool) }
#[rustc_dump_layout(debug)]
struct S065 { f0: u32, f1: Option<u8> }
#[rustc_dump_layout(debug)]
struct S066([u16; 3], char, i64);
#[rustc_dump_layout(debug)]
struct S067 { f0: Option<char>, f1: Option<u8>, f2: Option<bool>, f3: &'static u8, f4: [u16; 3], f5: i64 }
#[rustc_dump_layout(debug)]
struct S068 { f0: (u32, u8), f1: u16 }
#[rustc_dump_layout(debug)]
struct S069 { f0: (), f1: [u16; 3], f2: (u8, bool), f3: (), f4: &'static u8 }
#[rustc_dump_layout(debug)]
struct S070 { f0: NonZeroU16, f1: [u16; 3], f2: u8, f3: NonZeroU16 }
#[rustc_dump_layout(debug)]
#[repr(C)]
struct S071 { f0: Option<u8>, f1: u16, f2: NonZeroU16, f3: f64 }
#[rustc_dump_layout(debug)]
#[repr(C)]
struct S072 { f0: u8, f1: &'static [u8] }
#[rustc_dump_layout(debug)]
#[repr(C)]
struct S073 { f0: &'static [u8], f1: [u32; 0], f2: Option<char>, f3: u64, f4: &'static u8 }
#[rustc_dump_layout(debug)]
#[repr(C)]
struct S074 { f0: bool, f1: (u8, bool), f2: Option<u8>, f3: Option<bool> }
#[rustc_dump_layout(debug)]
#[repr(packed)]
struct S075 { f0: [u16; 3], f1: bool, f2: u128, f3: [u32; 0] }
#[rustc_dump_layout(debug)]
#[repr(packed)]
struct S076 { f0: [u32; 0], f1: u128, f2: Option<u8>, f3: &'static [u8] }
#[rustc_dump_layout(debug)]
#[repr(packed(2))]
struct S077 { f0: Option<bool>, f1: (), f2: [u16; 3] }
#[rustc_dump_layout(debug)]
#[repr(packed(4))]
struct S078 { f0: u64, f1: u128 }
#[rustc_dump_layout(debug)]
#[repr(align(8))]
struct S079 { f0: u8, f1: f64, f2: () }
#[rustc_dump_layout(debug)]
#[repr(align(16))]
struct S080 { f0: char, f1: PhantomData<u64> }
#[rustc_dump_layout(debug)]
#[repr(C, align(8))]
struct S081 { f0: Option<u8>, f1: i64, f2: f64 }
#[rustc_dump_layout(debug)]
#[repr(C, packed)]
struct S082 { f0: [u8; 3], f1: u8, f2: f64 }
#[rustc_dump_layout(debug)]
#[repr(align(4))]
struct S083 { f0: u128, f1: bool, f2: PhantomData<u64>, f3: (), f4: [u8; 3] }
#[rustc_dump_layout(debug)]
#[repr(transparent)]
struct S084 { f0: u32, f1: PhantomData<u8>, f2: () }
#[rustc_dump_layout(debug)]
#[repr(transparent)]
struct S085 { f0: Option<bool>, f1: PhantomData<u8>, f2: () }
#[rustc_dump_layout(debug)]
#[repr(C)]
struct S086 { f0: &'static u8, f1: Option<char>, f2: Option<u8> }
#[rustc_dump_layout(debug)]
#[repr(packed(1))]
struct S087 { f0: (u8, bool), f1: [u32; 0], f2: [u16; 3], f3: u64 }
#[rustc_dump_layout(debug)]
#[repr(align(2))]
struct S088 { f0: [u8; 3], f1: Option<bool>, f2: (u8, bool) }
#[rustc_dump_layout(debug)]
#[repr(C, packed(2))]
struct S089 { f0: bool, f1: u8, f2: u8, f3: u16, f4: () }
#[rustc_dump_layout(debug)]
#[repr(align(32))]
struct S090 { f0: (u32, u8), f1: u16, f2: [u16; 3], f3: char }
#[rustc_dump_layout(debug)]
struct S091 { f0: u8 }
#[rustc_dump_layout(debug)]
struct S092 {  }
#[rustc_dump_layout(debug)]
struct S093 { f0: u32, f1: ! }
#[rustc_dump_layout(debug)]
struct S094 { f0: u8, f1: u32, f2: [u8] }
#[rustc_dump_layout(debug)]
#[repr(C)]
struct S095 { f0: u8, f1: u16, f2: str }
#[rustc_dump_layout(debug)]
struct S096 { f0: u64, f1: dyn Tr }
#[rustc_dump_layout(debug)]
struct S097 { f0: u8, f1: Void }
#[rustc_dump_layout(debug)]
#[repr(packed)]
struct S098 { f0: u8, f1: u64, f2: [u16] }
#[repr(align(8))] struct Al8(u8);
#[repr(packed)] struct Pk(u8, u32);
#[repr(C)] struct Cz;
#[rustc_dump_layout(debug)]
struct S099 { f0: Al8, f1: u8 }
#[rustc_dump_layout(debug)]
struct S100 { f0: Pk, f1: u16, f2: u8 }
#[rustc_dump_layout(debug)]
#[repr(C)]
struct S101 { f0: Cz, f1: u8, f2: Cz }
#[rustc_dump_layout(debug)]
struct S102 { f0: [Al8; 0], f1: u8 }
#[rustc_dump_layout(debug)]
type T153 = (u8, u32, u16);
#[rustc_dump_layout(debug)]
type T154 = (u8, (u16, u8), u64);
#[rustc_dump_layout(debug)]
type T155 = (bool, u32, bool);
#[rustc_dump_layout(debug)]
type T156 = (char, u8);
#[rustc_dump_layout(debug)]
type T157 = (u8, char, u8);
#[rustc_dump_layout(debug)]
type T158 = ((), u8, ());
#[rustc_dump_layout(debug)]
type T159 = (u64, [u8]);
#[rustc_dump_layout(debug)]
type T160 = (Al8, u8);
#[rustc_dump_layout(debug)]
type T161 = (u8, Pk);
#[rustc_dump_layout(debug)]
type T162 = (&'static u8, bool, u32);
#[rustc_dump_layout(debug)]
type T163 = (u16, Option<NonZeroU16>, u8);
#[rustc_dump_layout(debug)]
type T164 = (u128, u8);
#[rustc_dump_layout(debug)]
type T165 = (i8, u128, bool);
#[rustc_dump_layout(debug)]
type T166 = (f32, f32);
#[rustc_dump_layout(debug)]
type T167 = (f64, u8);
#[rustc_dump_layout(debug)]
type T168 = (u8, f32, u8);
#[rustc_dump_layout(debug)]
union U01 { f0: u32, f1: f32 }
#[rustc_dump_layout(debug)]
union U02 { f0: u32, f1: u32 }
#[rustc_dump_layout(debug)]
union U03 { f0: u8, f1: u32 }
#[rustc_dump_layout(debug)]
#[repr(C)]
union U04 { f0: u32, f1: u32 }
#[rustc_dump_layout(debug)]
union U05 { f0: (u32, u32), f1: u64 }
#[rustc_dump_layout(debug)]
union U06 { f0: (), f1: u16 }
#[rustc_dump_layout(debug)]
#[repr(packed)]
union U07 { f0: u8, f1: u32 }
#[rustc_dump_layout(debug)]
#[repr(align(16))]
union U08 { f0: u8, f1: u64 }
#[rustc_dump_layout(debug)]
union U09 { f0: (u8, u32), f1: (u8, u32) }
#[rustc_dump_layout(debug)]
union U10 { f0: ManuallyDrop<String>, f1: u8 }
#[rustc_dump_layout(debug)]
union U11 { f0: f64, f1: u64 }
#[rustc_dump_layout(debug)]
#[repr(transparent)]
union U12 { f0: u32, f1: () }
#[rustc_dump_layout(debug)]
#[repr(simd)] struct V4([f32; 4]);
#[rustc_dump_layout(debug)]
#[repr(simd)] struct V3([u32; 3]);
#[rustc_dump_layout(debug)]
#[repr(simd)] struct V2([u64; 2]);
#[rustc_dump_layout(debug)]
#[repr(simd, packed)] struct V3p([u32; 3]);
#[rustc_dump_layout(debug)]
enum E001 { A }
#[rustc_dump_layout(debug)]
enum E002 { A, B }
#[rustc_dump_layout(debug)]
enum E003 { A, B, C }
#[rustc_dump_layout(debug)]
enum E004 { A(u8) }
#[rustc_dump_layout(debug)]
enum E005 { A(u32), B }
#[rustc_dump_layout(debug)]
enum E006 { A(Void), B(u32) }
#[rustc_dump_layout(debug)]
enum E007 { A(!), B }
#[rustc_dump_layout(debug)]
enum E008 { A(u8, !), B(u32) }
#[rustc_dump_layout(debug)]
enum E009 { A(bool), B, C }
#[rustc_dump_layout(debug)]
enum E010 { A(bool), B(bool) }
#[rustc_dump_layout(debug)]
enum E011 { A(char), B, C, D }
#[rustc_dump_layout(debug)]
enum E012 { A(u32), B(u16), C(u8) }
#[rustc_dump_layout(debug)]
enum E013 { A(u64), B(u8, u8), C }
#[rustc_dump_layout(debug)]
enum E014 { A(&'static u8), B(u32) }
#[rustc_dump_layout(debug)]
enum E015 { A(&'static u8), B(&'static u16) }
#[rustc_dump_layout(debug)]
enum E016 { A(u8, u32), B(u32, u8) }
#[rustc_dump_layout(debug)]
enum E017 { A = -1, B = 0, C = 1 }
#[rustc_dump_layout(debug)]
enum E018 { A = 100, B = 200 }
#[rustc_dump_layout(debug)]
enum E019 { A = -128, B = 127 }
#[rustc_dump_layout(debug)]
enum E020 { A = -129, B }
#[rustc_dump_layout(debug)]
enum E021 { A = 255, B }
#[rustc_dump_layout(debug)]
enum E022 { A = 65535, B = 0 }
#[rustc_dump_layout(debug)]
enum E023 { A = 4294967296, B }
#[rustc_dump_layout(debug)]
#[repr(u8)]
enum E024 { A, B }
#[rustc_dump_layout(debug)]
#[repr(u8)]
enum E025 { A(u32), B(u8) }
#[rustc_dump_layout(debug)]
#[repr(i32)]
enum E026 { A = -5, B(u16), C }
#[rustc_dump_layout(debug)]
#[repr(u64)]
enum E027 { A(u8), B }
#[rustc_dump_layout(debug)]
#[repr(C)]
enum E028 { A, B }
#[rustc_dump_layout(debug)]
#[repr(C)]
enum E029 { A(u8), B(u32) }
#[rustc_dump_layout(debug)]
#[repr(C)]
enum E030 { A(u64), B(u8, u16), C }
#[rustc_dump_layout(debug)]
#[repr(C, u8)]
enum E031 { A(u32), B }
#[rustc_dump_layout(debug)]
#[repr(C)]
enum E032 { A = -1, B = 3 }
#[rustc_dump_layout(debug)]
#[repr(isize)]
enum E033 { A = -1, B }
#[rustc_dump_layout(debug)]
#[repr(usize)]
enum E034 { A, B(u32) }
#[rustc_dump_layout(debug)]
#[repr(u16)]
enum E035 { A(Void), B }
#[rustc_dump_layout(debug)]
#[repr(C)]
enum E036 { A(Void), B(u8) }
#[rustc_dump_layout(debug)]
enum E037 { A(Void), B(Void) }
#[rustc_dump_layout(debug)]
enum E038 { A(Void, u32), B(u8) }
#[rustc_dump_layout(debug)]
enum E039 { A(Option<bool>), B, C }
#[rustc_dump_layout(debug)]
enum E040 { A(u32, bool), B(u32), C(u32) }
#[rustc_dump_layout(debug)]
enum E041 { A([u8; 16], bool), B(u64) }
#[rustc_dump_layout(debug)]
enum E042 { A(u8, [u64; 2], bool), B(u8), C(u16) }
#[rustc_dump_layout(debug)]
enum E043 { A(Al8), B(u8) }
#[rustc_dump_layout(debug)]
enum E044 { A(()), B(PhantomData<u8>) }
#[rustc_dump_layout(debug)]
enum E045 { A(u128), B }
#[rustc_dump_layout(debug)]
enum E046 { A(i128), B(u8) }
#[rustc_dump_layout(debug)]
enum E047 { A(String), B(u32) }
#[rustc_dump_layout(debug)]
enum E048 { A(Vec<u8>), B, C(u8) }
#[rustc_dump_layout(debug)]
enum E049 { A(f64), B(u64) }
#[rustc_dump_layout(debug)]
enum E050 { A(u32), B(f32) }
#[rustc_dump_layout(debug)]
enum E051 { A(*const u8), B(usize) }
#[rustc_dump_layout(debug)]
enum E052 { A(usize), B(&'static u8) }
#[rustc_dump_layout(debug)]
enum E053 { A(u8), B(i8) }
#[rustc_dump_layout(debug)]
enum E054 { A { x: u32, y: bool }, B { z: u16 } }
#[rustc_dump_layout(debug)]
enum E055 { A(Ordering), B(Ordering) }
#[rustc_dump_layout(debug)]
enum E056 { A(NonZeroU32), B, C }
#[rustc_dump_layout(debug)]
enum E057 { A(u16, NonZeroU16), B(u8) }
#[rustc_dump_layout(debug)]
enum E058 { V0, V1 }
#[rustc_dump_layout(debug)]
enum E059 { V0, V1, V2, V3, V4 }
#[rustc_dump_layout(debug)]
enum E060 { V0, V1, V2, V3, V4, V5, V6, V7, V8, V9, V10, V11, V12, V13, V14, V15 }
#[rustc_dump_layout(debug)]
enum E061 { V0, V1, V2, V3, V4, V5, V6, V7, V8, V9, V10, V11, V12, V13, V14, V15, V16, V17, V18, V19, V20, V21, V22, V23, V24, V25, V26, V27, V28, V29, V30, V31, V32, V33, V34, V35, V36, V37, V38, V39, V40, V41, V42, V43, V44, V45, V46, V47, V48, V49, V50, V51, V52, V53, V54, V55, V56, V57, V58, V59, V60, V61, V62, V63, V64, V65, V66, V67, V68, V69, V70, V71, V72, V73, V74, V75, V76, V77, V78, V79, V80, V81, V82, V83, V84, V85, V86, V87, V88, V89, V90, V91, V92, V93, V94, V95, V96, V97, V98, V99, V100, V101, V102, V103, V104, V105, V106, V107, V108, V109, V110, V111, V112, V113, V114, V115, V116, V117, V118, V119, V120, V121, V122, V123, V124, V125, V126, V127, V128, V129, V130, V131, V132, V133, V134, V135, V136, V137, V138, V139, V140, V141, V142, V143, V144, V145, V146, V147, V148, V149, V150, V151, V152, V153, V154, V155, V156, V157, V158, V159, V160, V161, V162, V163, V164, V165, V166, V167, V168, V169, V170, V171, V172, V173, V174, V175, V176, V177, V178, V179, V180, V181, V182, V183, V184, V185, V186, V187, V188, V189, V190, V191, V192, V193, V194, V195, V196, V197, V198, V199, V200, V201, V202, V203, V204, V205, V206, V207, V208, V209, V210, V211, V212, V213, V214, V215, V216, V217, V218, V219, V220, V221, V222, V223, V224, V225, V226, V227, V228, V229, V230, V231, V232, V233, V234, V235, V236, V237, V238, V239, V240, V241, V242, V243, V244, V245, V246, V247, V248, V249, V250, V251, V252, V253, V254 }
#[rustc_dump_layout(debug)]
enum E062 { V0, V1, V2, V3, V4, V5, V6, V7, V8, V9, V10, V11, V12, V13, V14, V15, V16, V17, V18, V19, V20, V21, V22, V23, V24, V25, V26, V27, V28, V29, V30, V31, V32, V33, V34, V35, V36, V37, V38, V39, V40, V41, V42, V43, V44, V45, V46, V47, V48, V49, V50, V51, V52, V53, V54, V55, V56, V57, V58, V59, V60, V61, V62, V63, V64, V65, V66, V67, V68, V69, V70, V71, V72, V73, V74, V75, V76, V77, V78, V79, V80, V81, V82, V83, V84, V85, V86, V87, V88, V89, V90, V91, V92, V93, V94, V95, V96, V97, V98, V99, V100, V101, V102, V103, V104, V105, V106, V107, V108, V109, V110, V111, V112, V113, V114, V115, V116, V117, V118, V119, V120, V121, V122, V123, V124, V125, V126, V127, V128, V129, V130, V131, V132, V133, V134, V135, V136, V137, V138, V139, V140, V141, V142, V143, V144, V145, V146, V147, V148, V149, V150, V151, V152, V153, V154, V155, V156, V157, V158, V159, V160, V161, V162, V163, V164, V165, V166, V167, V168, V169, V170, V171, V172, V173, V174, V175, V176, V177, V178, V179, V180, V181, V182, V183, V184, V185, V186, V187, V188, V189, V190, V191, V192, V193, V194, V195, V196, V197, V198, V199, V200, V201, V202, V203, V204, V205, V206, V207, V208, V209, V210, V211, V212, V213, V214, V215, V216, V217, V218, V219, V220, V221, V222, V223, V224, V225, V226, V227, V228, V229, V230, V231, V232, V233, V234, V235, V236, V237, V238, V239, V240, V241, V242, V243, V244, V245, V246, V247, V248, V249, V250, V251, V252, V253, V254, V255 }
#[rustc_dump_layout(debug)]
enum E063 { V0, V1, V2, V3, V4, V5, V6, V7, V8, V9, V10, V11, V12, V13, V14, V15, V16, V17, V18, V19, V20, V21, V22, V23, V24, V25, V26, V27, V28, V29, V30, V31, V32, V33, V34, V35, V36, V37, V38, V39, V40, V41, V42, V43, V44, V45, V46, V47, V48, V49, V50, V51, V52, V53, V54, V55, V56, V57, V58, V59, V60, V61, V62, V63, V64, V65, V66, V67, V68, V69, V70, V71, V72, V73, V74, V75, V76, V77, V78, V79, V80, V81, V82, V83, V84, V85, V86, V87, V88, V89, V90, V91, V92, V93, V94, V95, V96, V97, V98, V99, V100, V101, V102, V103, V104, V105, V106, V107, V108, V109, V110, V111, V112, V113, V114, V115, V116, V117, V118, V119, V120, V121, V122, V123, V124, V125, V126, V127, V128, V129, V130, V131, V132, V133, V134, V135, V136, V137, V138, V139, V140, V141, V142, V143, V144, V145, V146, V147, V148, V149, V150, V151, V152, V153, V154, V155, V156, V157, V158, V159, V160, V161, V162, V163, V164, V165, V166, V167, V168, V169, V170, V171, V172, V173, V174, V175, V176, V177, V178, V179, V180, V181, V182, V183, V184, V185, V186, V187, V188, V189, V190, V191, V192, V193, V194, V195, V196, V197, V198, V199, V200, V201, V202, V203, V204, V205, V206, V207, V208, V209, V210, V211, V212, V213, V214, V215, V216, V217, V218, V219, V220, V221, V222, V223, V224, V225, V226, V227, V228, V229, V230, V231, V232, V233, V234, V235, V236, V237, V238, V239, V240, V241, V242, V243, V244, V245, V246, V247, V248, V249, V250, V251, V252, V253, V254, V255, V256 }
#[rustc_dump_layout(debug)]
enum E064 { V0, V1, V2, V3, V4, V5, V6, V7, V8, V9, V10, V11, V12, V13, V14, V15, V16, V17, V18, V19, V20, V21, V22, V23, V24, V25, V26, V27, V28, V29, V30, V31, V32, V33, V34, V35, V36, V37, V38, V39, V40, V41, V42, V43, V44, V45, V46, V47, V48, V49, V50, V51, V52, V53, V54, V55, V56, V57, V58, V59, V60, V61, V62, V63, V64, V65, V66, V67, V68, V69, V70, V71, V72, V73, V74, V75, V76, V77, V78, V79, V80, V81, V82, V83, V84, V85, V86, V87, V88, V89, V90, V91, V92, V93, V94, V95, V96, V97, V98, V99, V100, V101, V102, V103, V104, V105, V106, V107, V108, V109, V110, V111, V112, V113, V114, V115, V116, V117, V118, V119, V120, V121, V122, V123, V124, V125, V126, V127, V128, V129, V130, V131, V132, V133, V134, V135, V136, V137, V138, V139, V140, V141, V142, V143, V144, V145, V146, V147, V148, V149, V150, V151, V152, V153, V154, V155, V156, V157, V158, V159, V160, V161, V162, V163, V164, V165, V166, V167, V168, V169, V170, V171, V172, V173, V174, V175, V176, V177, V178, V179, V180, V181, V182, V183, V184, V185, V186, V187, V188, V189, V190, V191, V192, V193, V194, V195, V196, V197, V198, V199, V200, V201, V202, V203, V204, V205, V206, V207, V208, V209, V210, V211, V212, V213, V214, V215, V216, V217, V218, V219, V220, V221, V222, V223, V224, V225, V226, V227, V228, V229, V230, V231, V232, V233, V234, V235, V236, V237, V238, V239, V240, V241, V242, V243, V244, V245, V246, V247, V248, V249, V250, V251, V252, V253, V254, V255, V256, V257, V258, V259, V260, V261, V262, V263, V264, V265, V266, V267, V268, V269, V270, V271, V272, V273, V274, V275, V276, V277, V278, V279, V280, V281, V282, V283, V284, V285, V286, V287, V288, V289, V290, V291, V292, V293, V294, V295, V296, V297, V298, V299 }
#[rustc_dump_layout(debug)]
enum E065 { V0, V1, V2, V3, V4, V5, V6, V7, V8, V9, V10, V11, V12, V13, V14, V15, V16, V17, V18, V19, V20, V21, V22, V23, V24, V25, V26, V27, V28, V29, V30, V31, V32, V33, V34, V35, V36, V37, V38, V39, V40, V41, V42, V43, V44, V45, V46, V47, V48, V49, V50, V51, V52, V53, V54, V55, V56, V57, V58, V59, V60, V61, V62, V63, V64, V65, V66, V67, V68, V69, V70, V71, V72, V73, V74, V75, V76, V77, V78, V79, V80, V81, V82, V83, V84, V85, V86, V87, V88, V89, V90, V91, V92, V93, V94, V95, V96, V97, V98, V99, V100, V101, V102, V103, V104, V105, V106, V107, V108, V109, V110, V111, V112, V113, V114, V115, V116, V117, V118, V119, V120, V121, V122, V123, V124, V125, V126, V127, V128, V129, V130, V131, V132, V133, V134, V135, V136, V137, V138, V139, V140, V141, V142, V143, V144, V145, V146, V147, V148, V149, V150, V151, V152, V153, V154, V155, V156, V157, V158, V159, V160, V161, V162, V163, V164, V165, V166, V167, V168, V169, V170, V171, V172, V173, V174, V175, V176, V177, V178, V179, V180, V181, V182, V183, V184, V185, V186, V187, V188, V189, V190, V191, V192, V193, V194, V195, V196, V197, V198, V199, V200, V201, V202, V203, V204, V205, V206, V207, V208, V209, V210, V211, V212, V213, V214, V215, V216, V217, V218, V219, V220, V221, V222, V223, V224, V225, V226, V227, V228, V229, V230, V231, V232, V233, V234, V235, V236, V237, V238, V239, V240, V241, V242, V243, V244, V245, V246, V247, V248, V249, V250, V251, V252, V253, W(bool) }
#[rustc_dump_layout(debug)]
enum E066 { V0(u8), V1, V2, V3(u8), V4, V5, V6(u8), V7, V8, V9(u8), V10, V11, V12(u8), V13, V14, V15(u8), V16, V17, V18(u8), V19, V20, V21(u8), V22, V23, V24(u8), V25, V26, V27(u8), V28, V29, V30(u8), V31, V32, V33(u8), V34, V35, V36(u8), V37, V38, V39(u8) }
#[rustc_dump_layout(debug)]
enum E067 { A(char), V0, V1, V2, V3, V4, V5, V6, V7, V8, V9, V10, V11, V12, V13, V14, V15, V16, V17, V18, V19, V20, V21, V22, V23, V24, V25, V26, V27, V28, V29 }
#[rustc_dump_layout(debug)]
enum E068 { A(u32, char), V0, V1, V2, V3, V4, V5, V6, V7, V8, V9 }
#[rustc_dump_layout(debug)]
#[repr(u8)]
enum E069 { V0, V1, V2, V3, V4, V5, V6, V7, V8, V9, V10, V11, V12, V13, V14, V15, V16, V17, V18, V19, V20, V21, V22, V23, V24, V25, V26, V27, V28, V29, V30, V31, V32, V33, V34, V35, V36, V37, V38, V39, V40, V41, V42, V43, V44, V45, V46, V47, V48, V49, V50, V51, V52, V53, V54, V55, V56, V57, V58, V59, V60, V61, V62, V63, V64, V65, V66, V67, V68, V69, V70, V71, V72, V73, V74, V75, V76, V77, V78, V79, V80, V81, V82, V83, V84, V85, V86, V87, V88, V89, V90, V91, V92, V93, V94, V95, V96, V97, V98, V99, V100, V101, V102, V103, V104, V105, V106, V107, V108, V109, V110, V111, V112, V113, V114, V115, V116, V117, V118, V119, V120, V121, V122, V123, V124, V125, V126, V127, V128, V129, V130, V131, V132, V133, V134, V135, V136, V137, V138, V139, V140, V141, V142, V143, V144, V145, V146, V147, V148, V149, V150, V151, V152, V153, V154, V155, V156, V157, V158, V159, V160, V161, V162, V163, V164, V165, V166, V167, V168, V169, V170, V171, V172, V173, V174, V175, V176, V177, V178, V179, V180, V181, V182, V183, V184, V185, V186, V187, V188, V189, V190, V191, V192, V193, V194, V195, V196, V197, V198, V199, V200, V201, V202, V203, V204, V205, V206, V207, V208, V209, V210, V211, V212, V213, V214, V215, V216, V217, V218, V219, V220, V221, V222, V223, V224, V225, V226, V227, V228, V229, V230, V231, V232, V233, V234, V235, V236, V237, V238, V239, V240, V241, V242, V243, V244, V245, V246, V247, V248, V249, V250, V251, V252, V253, V254, V255 }
#[rustc_dump_layout(debug)]
#[repr(i8)]
enum E070 { A = -128, B = -127, C = 127 }
#[rustc_dump_layout(debug)]
#[repr(C)]
enum E071 { V0([u8; 3]), V1(u128, ()), V2([u8; 3], [u32; 0]), V3(u16, [u32; 0], i64) }
#[rustc_dump_layout(debug)]
#[repr(i16)]
enum E072 { V0(bool, NonZeroU16), V1 }
#[rustc_dump_layout(debug)]
enum E073 { V0(u128), V1((u8, bool), u64, [u16; 3]), V2(bool, (u32, u8)), V3(char) }
#[rustc_dump_layout(debug)]
#[repr(i16)]
enum E074 { V0(Option<bool>, &'static [u8]), V1, V2([u16; 3], char), V3([u8; 3], (u8, bool), f64), V4((u8, bool), PhantomData<u64>, Option<char>) }
#[rustc_dump_layout(debug)]
enum E075 { V0, V1(&'static u8, &'static [u8], u16) }
#[rustc_dump_layout(debug)]
#[repr(C)]
enum E076 { V0(NonZeroU16), V1(&'static u8) }
#[rustc_dump_layout(debug)]
#[repr(i16)]
enum E077 { V0(u8), V1, V2(Void, &'static u8, (u32, u8)), V3(u16) }
#[rustc_dump_layout(debug)]
#[repr(C)]
enum E078 { V0(f64, u16), V1 }
#[rustc_dump_layout(debug)]
enum E079 { V0, V1 }
#[rustc_dump_layout(debug)]
enum E080 { V0([u8; 3]), V1, V2(Void, Void, &'static u8), V3(i64) }
#[rustc_dump_layout(debug)]
enum E081 { V0(bool, Option<char>, &'static u8), V1(bool, [u32; 0]), V2(u16) }
#[rustc_dump_layout(debug)]
enum E082 { V0, V1, V2([u32; 0], NonZeroU16, [u8; 3]) }
#[rustc_dump_layout(debug)]
#[repr(C)]
enum E083 { V0((), f64, u32), V1(u64), V2([u8; 3], Option<u8>), V3(char, bool, &'static u8) }
#[rustc_dump_layout(debug)]
#[repr(i16)]
enum E084 { V0(NonZeroU16, ()), V1, V2([u16; 3]), V3, V4 }
#[rustc_dump_layout(debug)]
#[repr(C)]
enum E085 { V0, V1, V2(i64), V3(f64, char, (u8, bool)) }
#[rustc_dump_layout(debug)]
enum E086 { V0([u8; 3]), V1, V2(bool, Void, u128), V3, V4 }
#[rustc_dump_layout(debug)]
enum E087 { V0(u16, u64), V1(i64, char), V2(u16, (u32, u8), Void), V3(u32, ()), V4([u8; 3]) }
#[rustc_dump_layout(debug)]
#[repr(u8)]
enum E088 { V0([u8; 3]), V1, V2 }
#[rustc_dump_layout(debug)]
#[repr(i16)]
enum E089 { V0, V1(Option<u8>, [u8; 3], u8), V2(f64, Void), V3(i64, Option<u8>, u32), V4(&'static [u8]) }
#[rustc_dump_layout(debug)]
enum E090 { V0(PhantomData<u64>), V1(i64), V2(Option<char>, Void) }
#[rustc_dump_layout(debug)]
#[repr(u8)]
enum E091 { V0(Option<char>, u8), V1(NonZeroU16), V2(&'static [u8], i64, Void), V3(&'static u8, bool) }
#[rustc_dump_layout(debug)]
#[repr(i16)]
enum E092 { V0(Option<bool>), V1([u8; 3], ()), V2, V3(&'static u8, (), [u32; 0]), V4(i64, u32, Option<u8>) }
#[rustc_dump_layout(debug)]
#[repr(C)]
enum E093 { V0(Option<char>), V1(bool), V2((), &'static u8), V3(u16, NonZeroU16) }
#[rustc_dump_layout(debug)]
#[repr(u8)]
enum E094 { V0(i64, [u8; 3]), V1(bool), V2(u32, (u32, u8)) }
#[rustc_dump_layout(debug)]
#[repr(i16)]
enum E095 { V0(u16, char), V1(Option<bool>), V2(bool, char), V3(bool, char) }
#[rustc_dump_layout(debug)]
type T169 = Option<E002>;
#[rustc_dump_layout(debug)]
type T170 = Option<E003>;
#[rustc_dump_layout(debug)]
type T171 = Option<E009>;
#[rustc_dump_layout(debug)]
type T172 = Option<E016>;
#[rustc_dump_layout(debug)]
type T173 = Option<E063>;
#[rustc_dump_layout(debug)]
type T174 = Option<E068>;
#[rustc_dump_layout(debug)]
type T175 = Option<Option<E003>>;
#[rustc_dump_layout(debug)]
type T176 = Result<E002, E002>;
#[rustc_dump_layout(debug)]
type T177 = Option<S001>;
#[rustc_dump_layout(debug)]
type T178 = Option<U01>;
