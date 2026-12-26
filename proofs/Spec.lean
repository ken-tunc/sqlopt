/-! Rules of `@opt` and `@sort`, and the properties P1-P7 of the design.
No Mathlib, no `sorry`. Atoms are opaque SQL conditions; `ρ` gives their
value for the row at hand, in SQL's three-valued logic. -/
namespace Spec

inductive V | f | u | t deriving DecidableEq, Repr
def V.and : V → V → V
  | .f, _ => .f | _, .f => .f | .t, .t => .t | _, _ => .u
def V.or : V → V → V
  | .t, _ => .t | _, .t => .t | .f, .f => .f | _, _ => .u
def V.le : V → V → Prop
  | .f, _ => True | .u, .f => False | .u, _ => True | .t, .t => True | .t, _ => False

theorem and_t {a b : V} (h : V.and a b = .t) : a = .t ∧ b = .t := by
  cases a <;> cases b <;> simp_all [V.and]
theorem and_true (a : V) : V.and a .t = a := by cases a <;> rfl
theorem or_false (a : V) : V.or a .f = a := by cases a <;> rfl
theorem le_refl (a : V) : V.le a a := by cases a <;> simp [V.le]
theorem le_t {a : V} (h : V.le .t a) : a = .t := by cases a <;> simp_all [V.le]
theorem or_mono {a b c d : V} : V.le a b → V.le c d → V.le (V.or a c) (V.or b d) := by
  cases a <;> cases b <;> cases c <;> cases d <;> simp [V.le, V.or]
theorem and_mono {a b c d : V} : V.le a b → V.le c d → V.le (V.and a c) (V.and b d) := by
  cases a <;> cases b <;> cases c <;> cases d <;> simp [V.le, V.and]
theorem le_or_right {a b c : V} : V.le a c → V.le a (V.or b c) := by
  cases a <;> cases b <;> cases c <;> simp [V.le, V.or]

/-! ## Conditions -/

inductive Op | and | or deriving DecidableEq
abbrev Mark := Option Nat          -- the name after `-- @opt`, if any
inductive T
  | atom (a : Nat)
  | list (op : Op) (items : List (Mark × T))
abbrev Sel := Nat → Bool           -- names selected in Go

def keep (on : Sel) : Mark → Bool
  | none => true
  | some i => on i

def unit : Op → V | .and => .t | .or => .f
def Op.app : Op → V → V → V | .and => V.and | .or => V.or

mutual
def eval (ρ : Nat → V) (on : Sel) : T → V
  | .atom a => ρ a
  | .list op l => evalL ρ on op l
def evalL (ρ : Nat → V) (on : Sel) (op : Op) : List (Mark × T) → V
  | [] => unit op
  | (m, x) :: l => if keep on m then op.app (eval ρ on x) (evalL ρ on op l) else evalL ρ on op l
end

/-- P1. A required condition holds for every row that WHERE keeps. -/
theorem required_holds {ρ on x} : ∀ {l : List (Mark × T)}, (none, x) ∈ l →
    evalL ρ on .and l = .t → eval ρ on x = .t
  | (m, y) :: l, hx, h => by
    simp only [evalL] at h
    cases hx with
    | head => simp [keep, Op.app] at h; exact (and_t h).1
    | tail _ hx =>
      split at h
      · exact required_holds hx (and_t h).2
      · exact required_holds hx h

/-- P2. An OR group is FALSE when none of its conditions is selected. -/
theorem empty_or {ρ on} : ∀ {l : List (Mark × T)}, (∀ p ∈ l, keep on p.1 = false) →
    evalL ρ on .or l = .f
  | [], _ => rfl
  | (m, y) :: l, h => by
    have h1 : keep on m = false := h (m, y) (by simp)
    simp only [evalL, h1]
    simpa using empty_or (fun q hq => h q (by simp [hq]))

/-- P2 for a whole WHERE: no permission selected, no row. -/
theorem no_permission_no_row {ρ on g} {l : List (Mark × T)} (hg : (none, .list .or g) ∈ l)
    (h : ∀ p ∈ g, keep on p.1 = false) : evalL ρ on .and l ≠ .t := by
  intro ht
  have := required_holds hg ht
  simp [eval, empty_or h] at this

/-! `AndOK s`: `s` holds for every name on an AND item. -/
mutual
def AndOK (s : Nat → Prop) : T → Prop
  | .atom _ => True
  | .list op l => AndOKL s op l
def AndOKL (s : Nat → Prop) (op : Op) : List (Mark × T) → Prop
  | [] => True
  | (m, x) :: l => (op = .and → ∀ i, m = some i → s i) ∧ AndOK s x ∧ AndOKL s op l
end

mutual
/-- P3, general form: when two selections agree on the names used by AND
items, the one with fewer names shows no more rows. -/
theorem fewer_le {ρ on on'} (sub : ∀ i, on i = true → on' i = true) :
    ∀ x, AndOK (fun i => on i = on' i) x → V.le (eval ρ on x) (eval ρ on' x)
  | .atom _, _ => le_refl _
  | .list op l, h => by simpa [eval] using fewer_leL sub op l (by simpa [AndOK] using h)
theorem fewer_leL {ρ on on'} (sub : ∀ i, on i = true → on' i = true) (op : Op) :
    ∀ l, AndOKL (fun i => on i = on' i) op l → V.le (evalL ρ on op l) (evalL ρ on' op l)
  | [], _ => le_refl _
  | (m, x) :: l, h => by
    simp only [AndOKL] at h
    obtain ⟨hm, hx, hl⟩ := h
    have e := fewer_le (ρ := ρ) sub x hx
    have es := fewer_leL (ρ := ρ) sub op l hl
    simp only [evalL]
    cases op with
    | and =>
      have : keep on m = keep on' m := by
        cases m with
        | none => rfl
        | some i => exact hm rfl i rfl
      rw [this]
      split
      · exact and_mono e es
      · exact es
    | or =>
      by_cases k : keep on m = true
      · have k' : keep on' m = true := by
          cases m with
          | none => rfl
          | some i => exact sub i k
        simp only [k, k', ite_true]; exact or_mono e es
      · rw [ite_eq_right k]
        split
        · exact le_or_right es
        · exact es
end

/-- A group that the generator accepts under OR: no `@opt` on an AND item. -/
def UnderOr (x : T) : Prop := AndOK (fun _ => False) x

mutual
theorem AndOK.weaken {s s' : Nat → Prop} (h : ∀ i, s i → s' i) : ∀ x, AndOK s x → AndOK s' x
  | .atom _, _ => trivial
  | .list op l, k => by simpa [AndOK] using AndOKL.weaken h op l (by simpa [AndOK] using k)
theorem AndOKL.weaken {s s' : Nat → Prop} (h : ∀ i, s i → s' i) (op : Op) :
    ∀ l, AndOKL s op l → AndOKL s' op l
  | [], _ => trivial
  | (_, x) :: l, k => by
    simp only [AndOKL] at k ⊢
    exact ⟨fun o i e => h i (k.1 o i e), AndOK.weaken h x k.2.1, AndOKL.weaken h op l k.2.2⟩
end

/-- P3 for permission groups: forgetting any selection never shows more. -/
theorem forget_permission {ρ on on'} {x : T} (ok : UnderOr x)
    (sub : ∀ i, on i = true → on' i = true) : V.le (eval ρ on x) (eval ρ on' x) :=
  fewer_le sub x (AndOK.weaken (fun _ h => h.elim) x ok)

/-- `on` without the name `n`. -/
def without (on : Sel) (n : Nat) : Sel := fun i => on i && i != n

/-- P3 for one name: if it marks no AND item, forgetting it never shows more.
This is why one name may not mark both an AND item and an OR item. -/
theorem forget_name {ρ on n} {x : T} (ok : AndOK (· ≠ n) x) :
    V.le (eval ρ (without on n) x) (eval ρ on x) := by
  refine fewer_le (fun i h => ?_) x (AndOK.weaken (fun i h => ?_) x ok)
  · simp [without] at h; exact h.1
  · simp [without, h]

/-- Why the rule is needed: an `@opt` on an AND item under OR. -/
example : ∃ (ρ : Nat → V) (x : T), eval ρ (fun _ => true) x = .f ∧ eval ρ (fun _ => false) x = .t :=
  ⟨fun a => if a = 0 then .t else .f,
   .list .or [(none, .list .and [(none, .atom 0), (some 0, .atom 1)])], by
     simp [eval, evalL, keep, Op.app, unit, V.and, V.or]⟩

/-- Why one name must not mark both an AND item and an OR item. The group
itself obeys `UnderOr`, yet forgetting name 0 shows the row. -/
example : ∃ (ρ : Nat → V) (l : List (Mark × T)),
    evalL ρ (fun _ => true) .and l = .f ∧ evalL ρ (fun _ => false) .and l = .t :=
  ⟨fun a => if a = 0 then .t else .f,
   [(some 0, .atom 1), (none, .list .or [(none, .atom 0), (some 0, .atom 1)])], by
     simp [eval, evalL, keep, Op.app, unit, V.and, V.or]⟩

/-! ## P5. The SQL text means what the template means

`print` is the renderer. `cond` is a parser with SQL's precedence (AND binds
tighter than OR) that computes the value. -/

inductive Tok | atom (a : Nat) | and | or | lp | rp | tt | ff deriving DecidableEq, Repr
def Op.tok : Op → Tok | .and => .and | .or => .or
def Op.unitTok : Op → Tok | .and => .tt | .or => .ff

mutual
def print (on : Sel) : T → List Tok
  | .atom a => [.atom a]
  | .list op l => .lp :: ((printL on op l).getD [op.unitTok] ++ [.rp])
/-- `none` when nothing is selected. -/
def printL (on : Sel) (op : Op) : List (Mark × T) → Option (List Tok)
  | [] => none
  | (m, x) :: l =>
    if keep on m then
      match printL on op l with
      | none => some (print on x)
      | some r => some (print on x ++ op.tok :: r)
    else printL on op l
end

mutual
def prim (ρ : Nat → V) : Nat → List Tok → Option (V × List Tok)
  | 0, _ => none
  | _+1, .atom a :: r => some (ρ a, r)
  | _+1, .tt :: r => some (.t, r)
  | _+1, .ff :: r => some (.f, r)
  | n+1, .lp :: r =>
    match disj ρ n r with
    | some (v, .rp :: r') => some (v, r')
    | _ => none
  | _+1, _ => none
def conj (ρ : Nat → V) : Nat → List Tok → Option (V × List Tok)
  | 0, _ => none
  | n+1, ts =>
    match prim ρ n ts with
    | some (v, .and :: r) => (conj ρ n r).map fun (w, r') => (V.and v w, r')
    | x => x
def disj (ρ : Nat → V) : Nat → List Tok → Option (V × List Tok)
  | 0, _ => none
  | n+1, ts =>
    match conj ρ n ts with
    | some (v, .or :: r) => (disj ρ n r).map fun (w, r') => (V.or v w, r')
    | x => x
end

mutual
def size : T → Nat
  | .atom _ => 1
  | .list _ l => 4 + sizeL l
def sizeL : List (Mark × T) → Nat
  | [] => 0
  | (_, x) :: l => 4 + size x + sizeL l
end

def noAnd : List Tok → Prop | .and :: _ => False | _ => True
def noOr : List Tok → Prop | .or :: _ => False | _ => True

theorem conj_one {ρ n ts v r} (h : prim ρ n ts = some (v, r)) (hr : noAnd r) :
    conj ρ (n+1) ts = some (v, r) := by
  simp only [conj, h]
  cases r with
  | nil => rfl
  | cons a r => cases a <;> simp_all [noAnd]
theorem disj_one {ρ n ts v r} (h : conj ρ n ts = some (v, r)) (hr : noOr r) :
    disj ρ (n+1) ts = some (v, r) := by
  simp only [disj, h]
  cases r with
  | nil => rfl
  | cons a r => cases a <;> simp_all [noOr]

theorem conj_and {ρ n ts v w r r'} (h : prim ρ n ts = some (v, .and :: r))
    (k : conj ρ n r = some (w, r')) : conj ρ (n+1) ts = some (V.and v w, r') := by
  simp [conj, h, k]
theorem disj_or {ρ n ts v w r r'} (h : conj ρ n ts = some (v, .or :: r))
    (k : disj ρ n r = some (w, r')) : disj ρ (n+1) ts = some (V.or v w, r') := by
  simp [disj, h, k]

theorem printL_none {ρ on op} : ∀ {l}, printL on op l = none → evalL ρ on op l = unit op
  | [], _ => rfl
  | (m, x) :: l, h => by
    simp only [printL] at h
    simp only [evalL]
    split at h
    · split at h <;> simp at h
    · rename_i k; simp only [k]; exact printL_none h

mutual
theorem prim_print {ρ on} : ∀ (x : T) (n : Nat) (r : List Tok), size x ≤ n →
    prim ρ n (print on x ++ r) = some (eval ρ on x, r)
  | .atom a, n, r, h => by
    cases n with
    | zero => simp [size] at h
    | succ n => simp [print, prim, eval]
  | .list op l, n, r, h => by
    simp only [size] at h
    obtain ⟨n, rfl⟩ : ∃ k, n = k + 4 := ⟨n - 4, by omega⟩
    have hl : sizeL l ≤ n := by omega
    simp only [print, List.cons_append, List.append_assoc, prim, eval]
    cases hp : printL on op l with
    | none =>
      rw [printL_none hp]
      cases op <;> simp [Op.unitTok, disj, conj, prim, unit]
    | some ts =>
      have := disj_print (ρ := ρ) op l ts (n + 3) (.rp :: r) hp (by omega) trivial trivial
      simp [this]
termination_by x => size x
decreasing_by all_goals simp only [size]; omega
theorem disj_print {ρ on} : ∀ (op : Op) (l : List (Mark × T)) (ts : List Tok) (n : Nat) (r : List Tok),
    printL on op l = some ts → sizeL l ≤ n → noAnd r → noOr r →
    disj ρ (n) (ts ++ r) = some (evalL ρ on op l, r)
  | .or, l, ts, n, r, hp, hs, ha, ho => or_print l ts n r hp hs ha ho
  | .and, l, ts, n, r, hp, hs, ha, ho => by
    cases l with
    | nil => simp [printL] at hp
    | cons p l =>
      obtain ⟨n, rfl⟩ : ∃ k, n = k + 1 := ⟨n - 1, by simp only [sizeL] at hs; omega⟩
      exact disj_one (and_print (p :: l) ts n r hp (by omega) ha) ho
termination_by _ l => sizeL l + 2
theorem and_print {ρ on} : ∀ (l : List (Mark × T)) (ts : List Tok) (n : Nat) (r : List Tok),
    printL on .and l = some ts → sizeL l ≤ n + 1 → noAnd r →
    conj ρ n (ts ++ r) = some (evalL ρ on .and l, r)
  | [], _, _, _, hp, _, _ => by simp [printL] at hp
  | (m, x) :: l, ts, n, r, hp, hs, ha => by
    simp only [sizeL] at hs
    obtain ⟨n, rfl⟩ : ∃ k, n = k + 1 := ⟨n - 1, by omega⟩
    simp only [printL] at hp
    simp only [evalL]
    split at hp
    · rename_i k
      simp only [k, ite_true]
      cases hq : printL on .and l with
      | none =>
        simp only [hq, Option.some.injEq] at hp; subst hp
        rw [printL_none hq, show Op.app .and (eval ρ on x) (unit .and) = eval ρ on x from and_true _]
        exact conj_one (prim_print x n r (by omega)) ha
      | some q =>
        simp only [hq, Option.some.injEq] at hp; subst hp
        have h1 := prim_print (ρ := ρ) (on := on) x n (.and :: (q ++ r)) (by omega)
        have h2 := and_print (ρ := ρ) l q n r hq (by omega) ha
        simpa [Op.tok, Op.app] using conj_and h1 h2
    · rename_i k
      simp only [k]
      exact and_print l ts (n+1) r hp (by omega) ha
termination_by l => sizeL l + 1
decreasing_by all_goals simp only [sizeL]; omega
theorem or_print {ρ on} : ∀ (l : List (Mark × T)) (ts : List Tok) (n : Nat) (r : List Tok),
    printL on .or l = some ts → sizeL l ≤ n → noAnd r → noOr r →
    disj ρ n (ts ++ r) = some (evalL ρ on .or l, r)
  | [], _, _, _, hp, _, _, _ => by simp [printL] at hp
  | (m, x) :: l, ts, n, r, hp, hs, ha, ho => by
    simp only [sizeL] at hs
    obtain ⟨n, rfl⟩ : ∃ k, n = k + 2 := ⟨n - 2, by omega⟩
    simp only [printL] at hp
    simp only [evalL]
    split at hp
    · rename_i k
      simp only [k, ite_true]
      cases hq : printL on .or l with
      | none =>
        simp only [hq, Option.some.injEq] at hp; subst hp
        rw [printL_none hq, show Op.app .or (eval ρ on x) (unit .or) = eval ρ on x from or_false _]
        exact disj_one (conj_one (prim_print x n r (by omega)) ha) ho
      | some q =>
        simp only [hq, Option.some.injEq] at hp; subst hp
        have h1 := conj_one (prim_print (ρ := ρ) (on := on) x n (.or :: (q ++ r)) (by omega)) trivial
        have h2 := or_print (ρ := ρ) l q (n+1) r hq (by omega) ha ho
        simpa [Op.tok, Op.app] using disj_or h1 h2
    · rename_i k
      simp only [k]
      exact or_print l ts (n+2) r hp (by omega) ha ho
termination_by l => sizeL l + 1
decreasing_by all_goals simp only [sizeL]; omega
end

/-- The text after WHERE. -/
def whereText (on : Sel) (op : Op) (l : List (Mark × T)) : List Tok :=
  (printL on op l).getD [op.unitTok]

/-- P5. Reading the rendered text with SQL's precedence gives the value of
the template, for every selection and every row. -/
theorem text_means_template (ρ on op l) :
    ∃ n, disj ρ n (whereText on op l) = some (evalL ρ on op l, []) := by
  refine ⟨sizeL l + 3, ?_⟩
  unfold whereText
  cases hp : printL on op l with
  | none => rw [printL_none hp]; cases op <;> simp [Op.unitTok, disj, conj, prim, unit]
  | some ts => simpa using disj_print (ρ := ρ) op l ts (sizeL l + 3) [] hp (by omega) trivial trivial

/-! ## Optional JOINs -/

/-- `needs i` is the fragment that must be selected before `i`. -/
def Closed (needs : Nat → Option Nat) (on : Sel) : Prop :=
  ∀ i j, on i = true → needs i = some j → on j = true

inductive Above (needs : Nat → Option Nat) : Nat → Nat → Prop
  | refl (i) : Above needs i i
  | up {i j k} : needs i = some j → Above needs j k → Above needs i k

/-- P6, scope part. If every alias a fragment uses comes from a JOIN above it
(what the generator computes), then in every selection that the Go types and
the run-time check allow, all aliases in the SQL are defined. -/
theorem aliases_defined {needs on} (c : Closed needs on) {i j} (h : Above needs i j)
    (hi : on i = true) : on j = true := by
  induction h with
  | refl => exact hi
  | up e _ ih => exact ih (c _ _ hi e)

/-! ## P7. Sorting -/

variable {α : Type}

/-- ORDER BY: keys before the `@sort` keys, the chosen ones, keys after. -/
def order (pre picks post : List α) : List α := pre ++ picks ++ post

def cmp (ks : List (α → α → Ordering)) (a b : α) : Ordering :=
  match ks with
  | [] => .eq
  | k :: ks => match k a b with
    | .eq => cmp ks a b
    | o => o

/-- Chosen keys keep the order in which Go gave them. -/
theorem picks_in_order (pre picks post : List α) : List.Sublist picks (order pre picks post) := by
  unfold order
  exact (List.sublist_append_right pre picks).trans (List.sublist_append_left _ post)

/-- If a key without a marker tells any two rows apart (such as d.id), the
order is fully determined whatever is chosen: no row is lost or repeated
between pages. -/
theorem order_total {k : α → α → Ordering} {pre picks post} (hk : k ∈ post)
    (uniq : ∀ a b, k a b = .eq → a = b) {a b : α} (ne : a ≠ b) :
    cmp (order pre picks post) a b ≠ .eq := by
  have : ∀ ks : List (α → α → Ordering), k ∈ ks → cmp ks a b ≠ .eq := by
    intro ks
    induction ks with
    | nil => simp
    | cons x xs ih =>
      intro hm h
      simp only [cmp] at h
      cases hx : x a b with
      | eq =>
        simp only [hx] at h
        cases hm with
        | head => exact ne (uniq a b hx)
        | tail _ hm => exact ih hm h
      | lt => simp [hx] at h
      | gt => simp [hx] at h
  exact this _ (by simp [order, hk])

/-! ## P4. Placeholders are numbered by first use -/

def number (seen : List Nat) (p : Nat) : List Nat × Nat :=
  match seen.idxOf? p with
  | some i => (seen, i)
  | none => (seen ++ [p], seen.length)
def numbers : List Nat → List Nat → List Nat × List Nat
  | seen, [] => (seen, [])
  | seen, p :: ps =>
    let (s, i) := number seen p
    let (s', is) := numbers s ps
    (s', i :: is)

theorem number_ok (seen p) : (number seen p).1[(number seen p).2]? = some p := by
  unfold number
  split
  · next i h =>
    obtain ⟨hl, he, _⟩ := List.idxOf?_eq_some_iff.mp h
    simpa [List.getElem?_eq_getElem hl] using he
  · simp
theorem number_prefix (seen p) : ∃ t, (number seen p).1 = seen ++ t := by
  unfold number; split
  · exact ⟨[], by simp⟩
  · exact ⟨[p], rfl⟩
theorem numbers_prefix (ps seen) : ∃ t, (numbers seen ps).1 = seen ++ t := by
  induction ps generalizing seen with
  | nil => exact ⟨[], by simp [numbers]⟩
  | cons p ps ih =>
    obtain ⟨t, ht⟩ := number_prefix seen p
    obtain ⟨t', ht'⟩ := ih (number seen p).1
    exact ⟨t ++ t', by simp only [numbers]; rw [ht', ht, List.append_assoc]⟩

/-- P4. The k-th placeholder is bound to the k-th value written in the SQL. -/
theorem placeholders_ok (ps seen : List Nat) :
    (numbers seen ps).2.map ((numbers seen ps).1[·]?) = ps.map some := by
  induction ps generalizing seen with
  | nil => rfl
  | cons p ps ih =>
    simp only [numbers, List.map_cons, List.cons.injEq]
    refine ⟨?_, ih _⟩
    obtain ⟨t, ht⟩ := numbers_prefix ps (number seen p).1
    rw [ht, List.getElem?_append_left, number_ok]
    exact (List.getElem?_eq_some_iff.mp (number_ok seen p)).1

end Spec
