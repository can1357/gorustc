package hir

import "testing"

// golden holds printer snapshots of the test owners.
var golden = map[string]string{
	"foo-ids": `(fn 0:10 foo
  (generics
    (type-param#9 T 0:11)
    (pred#10 inline (path#11 Def(TyParam,0:11) T#12) (bound (trait-ref#13 Def(Trait,1:6) Clone#14)))
    (pred#15 where (path#16 Def(TyParam,0:11) T#17) (bound (trait-ref#18 Def(Trait,1:7) Copy#19))))
  (sig
    (inputs
      (path#1 Def(TyParam,0:11) T#2)
      (path#3 Def(Struct,1:5) (Vec#4 (path#5 Def(TyParam,0:11) T#6))))
    ->
    (path#7 PrimTy(usize) usize#8))
  (body
    (params (param#20 (bind#21 x)) (param#22 (bind#23 v)))
    (block-expr#24 block#25
      (let#28 (bind#29 mut n) = (lit#27 0usize))
      (expr-stmt#30
        (if#31
          (drop-temps#32 (==#33 (path#34 Local(29) n#35) (lit#36 0)))
          (block-expr#37 block#38 (semi#39 (assign#40 (path#42 Local(29) n#43) (lit#41 1))))
          (block-expr#44 block#45 (semi#46 (+=#47 (path#49 Local(29) n#50) (lit#48 2))))))
      (semi#51
        (match#52
          (method-call#53 len#54 (path#55 Local(23) v#56))
          (arm#57 (expr-pat#58 (lit#59 0)) (path#60 Local(29) n#61))
          (arm#62
            (bind#63 len @ (range#64 (lit#65 1) ..= (lit#66 5)))
            (if (>#67 (path#68 Local(63) len#69) (lit#70 2)))
            (path#71 Local(63) len#72))
          (arm#73 _#74 (lit#75 3))))
      (expr-stmt#76 (loop#77 (block#78 (semi#79 (break#80 ->#77)))))
      (let#92
        (bind#93 c)
        =
        (closure#82 0:12
          (decl (inputs (path#83 PrimTy(usize) usize#84)))
          (body
            (params (param#85 (bind#86 a)))
            (+#87 (path#88 Local(86) a#89) (path#90 Local(29) n#91)))))
      (let#104
        (bind#105 p)
        =
        (struct#95
          (path Def(Struct,0:20) Point#96)
          (field#97 x (lit#98 1))
          (field#99 y (call#100 (path#101 Local(93) c#102) (lit#103 2)))))
      (method-call#106 count#107 (method-call#108 iter#109 (path#110 Local(23) v#111))))))`,
	"foo": `(fn 0:10 foo
  (generics
    (type-param T 0:11)
    (pred inline (path Def(TyParam,0:11) T) (bound (trait-ref Def(Trait,1:6) Clone)))
    (pred where (path Def(TyParam,0:11) T) (bound (trait-ref Def(Trait,1:7) Copy))))
  (sig
    (inputs (path Def(TyParam,0:11) T) (path Def(Struct,1:5) (Vec (path Def(TyParam,0:11) T))))
    ->
    (path PrimTy(usize) usize))
  (body
    (params (param (bind x)) (param (bind v)))
    (block
      (let (bind mut n) = (lit 0usize))
      (expr-stmt
        (if
          (drop-temps (== (path Local(29) n) (lit 0)))
          (block (semi (assign (path Local(29) n) (lit 1))))
          (block (semi (+= (path Local(29) n) (lit 2))))))
      (semi
        (match
          (method-call len (path Local(23) v))
          (arm (lit 0) (path Local(29) n))
          (arm
            (bind len @ (range (lit 1) ..= (lit 5)))
            (if (> (path Local(63) len) (lit 2)))
            (path Local(63) len))
          (arm _ (lit 3))))
      (expr-stmt (loop (block (semi (break)))))
      (let
        (bind c)
        =
        (closure 0:12
          (decl (inputs (path PrimTy(usize) usize)))
          (body (params (param (bind a))) (+ (path Local(86) a) (path Local(29) n)))))
      (let
        (bind p)
        =
        (struct
          (path Def(Struct,0:20) Point)
          (field x (lit 1))
          (field y (call (path Local(93) c) (lit 2)))))
      (method-call count (method-call iter (path Local(23) v))))))`,
	"trait":      `(trait 0:30 Shape (items 0:31 0:33))`,
	"assoc-type": `(trait-item 0:31 type Area (bounds (bound (trait-ref#1 Def(Trait,1:7) Copy#2))))`,
	"default-method": `(trait-item 0:33 fn describe
  (sig &self (inputs (ref#8 (path#9 SelfTyParam(0:30) Self#10))) -> (path#1 PrimTy(usize) usize#2))
  (body (params (param#3 (bind#4 self))) (block-expr#5 block#6 (lit#7 0))))`,
	"impl": `(impl 0:40
  (trait-ref#1 Def(Trait,0:30) Shape#2)
  for
  (path#3 SelfTyAlias(0:40,trait-impl) Point#4)
  (items 0:41))`,
	"impl-type": `(impl-item 0:41 (implements 0:31) type Area (path#1 PrimTy(u32) u32#2))`,
	"enum": `(enum 0:50 E
  (variant#1 A 0:51 (unit-ctor#2 0:52) = (anon-const#3 0:53 (body (lit#4 1))))
  (variant#5 B 0:54 (tuple-ctor#6 0:55) (field#7 0 0:56 (path#8 PrimTy(u8) u8#9)))
  (variant#10 C 0:57 struct-fields (field#11 f 0:58 (path#12 PrimTy(u8) u8#13))))`,
	"pat":               `(bind len @ (range (lit 1) ..= (lit 5)))`,
	"closure-no-bodies": `(closure 0:12 (decl (inputs (path PrimTy(usize) usize))) body#87)`,
}

func TestPrinterSnapshots(t *testing.T) {
	got := map[string]string{}
	f := buildFoo()
	o, _ := indexTest(f.item, f.bodies, f.n)
	got["foo-ids"] = PrintOwner(o)
	got["foo"] = PrintOwnerWith(o, PrintOptions{})
	trait, area, describe, db, na, nd := buildShape()
	to, _ := indexTest(trait, nil, 1)
	ao, _ := indexTest(area, nil, na)
	do, _ := indexTest(describe, db, nd)
	got["trait"], got["assoc-type"], got["default-method"] = PrintOwner(to), PrintOwner(ao), PrintOwner(do)
	impl, it, ni, nt := buildImpl()
	io, _ := indexTest(impl, nil, ni)
	iio, _ := indexTest(it, nil, nt)
	got["impl"], got["impl-type"] = PrintOwner(io), PrintOwner(iio)
	e, eb, ne := buildEnum()
	eo, _ := indexTest(e, eb, ne)
	got["enum"] = PrintOwner(eo)
	got["pat"] = PrintPat(f.bindLen)
	got["closure-no-bodies"] = PrintExpr(f.closure)
	for name, want := range golden {
		if got[name] != want {
			t.Errorf("%s:\n got:\n%s\nwant:\n%s", name, got[name], want)
		}
	}
	if len(got) != len(golden) {
		t.Errorf("snapshot set mismatch: %d vs %d", len(got), len(golden))
	}
	// Printing is deterministic.
	if PrintOwner(o) != got["foo-ids"] {
		t.Errorf("printer is not deterministic")
	}
}
