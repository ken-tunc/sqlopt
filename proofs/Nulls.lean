import Query
/-! Which result columns outer joins can turn into NULL: the analysis behind
`MayBeNull` in internal/query/facts.go, and the proof that it misses none.

Joins are a tree here, so parentheses are covered: `a LEFT JOIN (b JOIN c ON ..) ON ..`.
What a condition or an expression computes does not matter for the proof, so it is
any function of the row and of the selected names. Its subqueries are listed only
because the analysis reads them too. -/
namespace Nulls
open Spec Whole

mutual
inductive Query
  | select (src : From) (wh : Cond) (cols : Cols) (post : Post)
  | set (f : List Row → List Row → List Row) (a b : Query)  -- UNION and the like
inductive From
  | one                                          -- SELECT without FROM
  | rel (x : Nat) (r : Rel)
  | join (m : Mark) (k : Kind) (l r : From) (on : Cond)
inductive Rel
  | table (t : Nat)
  | sub (q : Query)
  | cte (q : Query)                              -- the name of WITH name AS (q)
  | fn (f : Env → List Row)                      -- a function, VALUES
inductive Cond
  | mk (f : Sel → Env → V) (qs : Queries)
inductive Cols
  | nil
  | ref (x c : Nat) (l : Cols)                   -- x.c
  | expr (f : Sel → List Env → Env → Option Nat) (qs : Queries) (l : Cols)
/-- `each`: every result row comes from one row that WHERE keeps, and `pick` tells
from which ones: all, those of DISTINCT, ORDER BY or LIMIT, or one of every group of
GROUP BY. `single`: an aggregate without GROUP BY, which gives a row even for no rows. -/
inductive Post
  | each (pick : List Env → List Nat)
  | single
inductive Queries
  | nil
  | cons (q : Query) (l : Queries)
end

/-! ## What a query returns -/

/-- The relations of a FROM. -/
def From.rels : From → List (Nat × Rel)
  | .one => []
  | .rel x r => [(x, r)]
  | .join _ _ l r _ => l.rels ++ r.rels
def From.aliases (f : From) : List Nat := f.rels.map (·.1)

/-- `a` with the relations `xs` as they are in `b`. -/
def over (xs : List Nat) (b a : Env) : Env := fun y => if y ∈ xs then b y else a y

/-- One join: `L` are the rows of the left side and `R` gives those of the right
side, which can depend on the left row (LATERAL). `e` is the row around the query. -/
def joined (k : Kind) (xs : List Nat) (e : Env) (R : Env → List Env) (ok : Env → V) (L : List Env) : List Env :=
  L.flatMap (fun a =>
    let m := (R a).filter fun b => ok b = .t
    if keepsLeft k && m.isEmpty then [a] else m) ++
  if keepsRight k then (R e).filter fun b => L.all fun a => ok (over xs b a) ≠ .t else []

def Cond.eval (sel : Sel) (e : Env) : Cond → V
  | .mk f _ => f sel e
def Cols.row (sel : Sel) (all : List Env) (e : Env) : Cols → Row
  | .nil, _ => none
  | .ref x c _, 0 => (e x).bind (· c)
  | .expr f _ _, 0 => f sel all e
  | .ref _ _ l, n+1 => l.row sel all e n
  | .expr _ _ l, n+1 => l.row sel all e n

mutual
def Rel.eval (db : Db) (sel : Sel) (e : Env) : Rel → List Row
  | .table t => db t
  | .sub q => q.eval db sel e
  | .cte q => q.eval db sel e
  | .fn f => f e
def From.eval (db : Db) (sel : Sel) (e : Env) : From → List Env
  | .one => [e]
  | .rel x r => (r.eval db sel e).map (Whole.bind e x)
  | .join m k l r on =>
    if keep sel m then
      joined k r.aliases e (fun a => r.eval db sel a) (on.eval sel) (l.eval db sel e)
    else l.eval db sel e
def Query.eval (db : Db) (sel : Sel) (e : Env) : Query → List Row
  | .select src wh cols post =>
    let e0 := enter src.aliases e
    let kept := (src.eval db sel e0).filter fun a => wh.eval sel a = .t
    match post with
    | .each pick => ((pick kept).filterMap (kept[·]?)).map fun a => cols.row sel kept a
    | .single => [cols.row sel kept e0]
  | .set f a b => f (a.eval db sel e) (b.eval db sel e)
end

/-! ## The analysis -/

/-- The relations that can be missing in a row: those on a side of an outer join
whose rows may have no partner on the other side. Markers make no difference. -/
def From.nullable : From → List (Nat × Rel)
  | .one | .rel _ _ => []
  | .join _ k l r _ => (if keepsRight k then l.rels else l.nullable) ++ (if keepsLeft k then r.rels else r.nullable)

/-- Whether a relation is the table `t`, or something that can contain it. -/
def Rel.reads (t : Nat) : Rel → Bool
  | .table u => u == t
  | _ => true

mutual
/-- `MayBeNull`: whether a column of the table `t` that is never NULL in the table
can be NULL in the result. Inside a condition, a UNION is harmless. -/
def Query.may (t : Nat) (cond : Bool) : Query → Bool
  | .select src wh cols _ =>
    src.nullable.any (·.2.reads t) || src.may t cond || wh.may t || cols.may t cond
  | .set _ a b => !cond || a.may t cond || b.may t cond
def From.may (t : Nat) (cond : Bool) : From → Bool
  | .one => false
  | .rel _ r => r.may t cond
  | .join _ _ l r on => l.may t cond || r.may t cond || on.may t
def Rel.may (t : Nat) (cond : Bool) : Rel → Bool
  | .table _ | .fn _ => false
  | .sub q => q.may t cond
  | .cte q => q.may t false                      -- WITH is outside of the condition
def Cond.may (t : Nat) : Cond → Bool
  | .mk _ qs => qs.may t true
def Cols.may (t : Nat) (cond : Bool) : Cols → Bool
  | .nil => false
  | .ref _ _ l => l.may t cond
  | .expr _ qs l => qs.may t cond || l.may t cond
def Queries.may (t : Nat) (cond : Bool) : Queries → Bool
  | .nil => false
  | .cons q l => q.may t cond || l.may t cond
end

/-! ## Where a result column comes from

The database reports the table and the column behind a result column, through
subqueries too, and nothing for an expression. `Scope` has this for the relations
in sight. A relation whose JOIN is not selected has no columns. -/

abbrev Origin := Nat → Option (Nat × Nat)
abbrev Scope := Nat → Origin

def hide (xs : List Nat) (s : Scope) : Scope := fun y => if y ∈ xs then fun _ => none else s y
def Scope.add (s : Scope) (x : Nat) (o : Origin) : Scope := fun y => if y = x then o else s y

def Cols.origin (s : Scope) : Cols → Origin
  | .nil, _ => none
  | .ref x c _, 0 => s x c
  | .expr _ _ _, 0 => none
  | .ref _ _ l, n+1 => l.origin s n
  | .expr _ _ l, n+1 => l.origin s n

mutual
def Rel.origin (sel : Sel) (s : Scope) : Rel → Origin
  | .table t => fun c => some (t, c)
  | .sub q => q.origin sel s
  | .cte q => q.origin sel s
  | .fn _ => fun _ => none
def From.scope (sel : Sel) (s : Scope) : From → Scope
  | .one => s
  | .rel x r => s.add x (r.origin sel s)
  | .join m _ l r _ => if keep sel m then r.scope sel (l.scope sel s) else l.scope sel s
def Query.origin (sel : Sel) (s : Scope) : Query → Origin
  | .select src _ cols post =>
    let s0 := hide src.aliases s
    match post with
    | .each _ => cols.origin (src.scope sel s0)
    | .single => cols.origin s0                  -- only columns of the queries around it
  | .set _ a _ => a.origin sel s
end

/-! ## The proof for columns -/

/-- In the row `e`, the columns that come from `t.d` are not NULL. -/
def Good (t d : Nat) (s : Scope) (e : Env) : Prop :=
  ∀ x c, s x c = some (t, d) → (e x).bind (· c) ≠ none

theorem Cols.row_good {t d s e sel all} (h : Good t d s e) :
    ∀ (l : Cols) (n : Nat), l.origin s n = some (t, d) → l.row sel all e n ≠ none
  | .nil, _, ho => by simp [Cols.origin] at ho
  | .ref x c _, 0, ho => h x c ho
  | .expr _ _ _, 0, ho => by simp [Cols.origin] at ho
  | .ref _ _ l, n+1, ho => Cols.row_good h l n ho
  | .expr _ _ l, n+1, ho => Cols.row_good h l n ho

theorem Good.enter {t d s e} (xs : List Nat) (h : Good t d s e) : Good t d (hide xs s) (enter xs e) := by
  intro x c ho
  by_cases hx : x ∈ xs
  · simp [hide, hx] at ho
  · simp only [hide, hx, ite_false] at ho
    simpa [Whole.enter, hx] using h x c ho

/-- Without the relations of `f`, a row is still good if none of them can contain `t`. -/
theorem From.absent {t d sel} : ∀ (f : From) (s : Scope) (e : Env), f.rels.any (·.2.reads t) = false →
    Good t d s e → Good t d (f.scope sel s) e
  | .one, _, _, _, h => by simpa [From.scope] using h
  | .rel x r, s, e, hr, h => by
    intro y c ho
    cases r with
    | table u =>
      simp only [From.scope, Scope.add, Rel.origin] at ho
      split at ho
      · simp [From.rels, Rel.reads] at hr ho; exact absurd ho.1 hr
      · exact h y c ho
    | _ => simp [From.rels, Rel.reads] at hr
  | .join m k l r on, s, e, hr, h => by
    simp only [From.rels, List.any_append, Bool.or_eq_false_iff] at hr
    have hl := l.absent (sel := sel) s e hr.1 h
    simp only [From.scope]
    split
    · exact r.absent _ e hr.2 hl
    · exact hl

theorem From.nullable_rels : ∀ (f : From), ∀ p ∈ f.nullable, p ∈ f.rels
  | .one, p, h => by simp [From.nullable] at h
  | .rel _ _, p, h => by simp [From.nullable] at h
  | .join m k l r on, p, h => by
    simp only [From.nullable, List.mem_append] at h
    simp only [From.rels, List.mem_append]
    rcases h with h | h
    · split at h
      · exact .inl h
      · exact .inl (l.nullable_rels p h)
    · split at h
      · exact .inr h
      · exact .inr (r.nullable_rels p h)

theorem From.nullable_reads {t} (f : From) (h : f.rels.any (·.2.reads t) = false) :
    f.nullable.any (·.2.reads t) = false := by
  simp only [List.any_eq_false] at *
  exact fun p hp => h p (f.nullable_rels p hp)

mutual
theorem Rel.good {db t d sel} (hd : ∀ r ∈ db t, r d ≠ none) : ∀ (r : Rel) (s : Scope) (e : Env),
    r.may t false = false → Good t d s e →
    ∀ w ∈ r.eval db sel e, ∀ c, r.origin sel s c = some (t, d) → w c ≠ none
  | .table u, s, e, _, _, w, hw, c, ho => by
    simp only [Rel.origin, Option.some.injEq, Prod.mk.injEq] at ho
    obtain ⟨rfl, rfl⟩ := ho
    exact hd w (by simpa [Rel.eval] using hw)
  | .sub q, s, e, hm, h, w, hw, c, ho =>
    q.good hd s e (by simpa [Rel.may] using hm) h w (by simpa [Rel.eval] using hw) c (by simpa [Rel.origin] using ho)
  | .cte q, s, e, hm, h, w, hw, c, ho =>
    q.good hd s e (by simpa [Rel.may] using hm) h w (by simpa [Rel.eval] using hw) c (by simpa [Rel.origin] using ho)
  | .fn _, _, _, _, _, _, _, _, ho => by simp [Rel.origin] at ho
theorem From.good {db t d sel} (hd : ∀ r ∈ db t, r d ≠ none) : ∀ (f : From) (s : Scope) (e : Env),
    f.nullable.any (·.2.reads t) = false → f.may t false = false → Good t d s e →
    ∀ a ∈ f.eval db sel e, Good t d (f.scope sel s) a
  | .one, s, e, _, _, h, a, ha => by
    simp only [From.eval, List.mem_singleton] at ha
    simpa [From.scope, ha] using h
  | .rel x r, s, e, _, hm, h, a, ha => by
    simp only [From.eval, List.mem_map] at ha
    obtain ⟨w, hw, rfl⟩ := ha
    intro y c ho
    simp only [From.scope, Scope.add] at ho
    by_cases hy : y = x
    · simp only [hy, ite_true] at ho
      simpa [Whole.bind, hy] using r.good hd s e (by simpa [From.may] using hm) h w hw c ho
    · simp only [hy, ite_false] at ho
      simpa [Whole.bind, hy] using h y c ho
  | .join m k l r on, s, e, hn, hm, h, a, ha => by
    simp only [From.nullable, List.any_append, Bool.or_eq_false_iff] at hn
    simp only [From.may, Bool.or_eq_false_iff] at hm
    have hnl : l.nullable.any (·.2.reads t) = false ∧
        (keepsRight k = true → l.rels.any (·.2.reads t) = false) := by
      refine ⟨?_, fun hk => by simpa [hk] using hn.1⟩
      cases hk : keepsRight k
      · simpa [hk] using hn.1
      · exact l.nullable_reads (by simpa [hk] using hn.1)
    have hnr : r.nullable.any (·.2.reads t) = false ∧
        (keepsLeft k = true → r.rels.any (·.2.reads t) = false) := by
      refine ⟨?_, fun hk => by simpa [hk] using hn.2⟩
      cases hk : keepsLeft k
      · simpa [hk] using hn.2
      · exact r.nullable_reads (by simpa [hk] using hn.2)
    have hl := l.good (sel := sel) hd s e hnl.1 hm.1.1 h
    simp only [From.eval] at ha
    simp only [From.scope]
    split at ha
    · rename_i hsel
      simp only [hsel, ite_true]
      simp only [joined, List.mem_append, List.mem_flatMap] at ha
      rcases ha with ⟨b, hb, ha⟩ | ha
      · split at ha
        · rename_i hk
          simp only [Bool.and_eq_true] at hk
          simp only [List.mem_singleton] at ha
          subst ha
          exact r.absent _ a (hnr.2 hk.1) (hl a hb)
        · exact r.good hd _ b hnr.1 hm.1.2 (hl b hb) a (List.mem_filter.1 ha).1
      · split at ha
        · rename_i hk
          exact r.good hd _ e hnr.1 hm.1.2 (l.absent s e (hnl.2 hk) h) a (List.mem_filter.1 ha).1
        · simp at ha
    · rename_i hsel
      simp only [hsel]
      exact hl a ha
theorem Query.good {db t d sel} (hd : ∀ r ∈ db t, r d ≠ none) : ∀ (q : Query) (s : Scope) (e : Env),
    q.may t false = false → Good t d s e →
    ∀ w ∈ q.eval db sel e, ∀ c, q.origin sel s c = some (t, d) → w c ≠ none
  | .select src wh cols (.each pick), s, e, hm, h, w, hw, c, ho => by
    simp only [Query.may, Bool.or_eq_false_iff] at hm
    simp only [Query.eval, List.mem_map, List.mem_filterMap] at hw
    obtain ⟨a, ⟨i, _, hi⟩, rfl⟩ := hw
    have ha := (List.mem_filter.1 (List.mem_of_getElem? hi)).1
    exact Cols.row_good (src.good hd _ _ hm.1.1.1 hm.1.1.2 (h.enter _) a ha) cols c (by simpa [Query.origin] using ho)
  | .select src wh cols .single, s, e, _, h, w, hw, c, ho => by
    simp only [Query.eval, List.mem_singleton] at hw
    subst hw
    exact Cols.row_good (h.enter _) cols c (by simpa [Query.origin] using ho)
  | .set _ _ _, _, _, hm, _, _, _, _, _ => by simp [Query.may] at hm
end

/-- P10. If the analysis says that no join can turn columns of the table `t` into
NULL, then a result column that comes from a column of `t` without NULLs has none,
whatever is selected and whatever is in the other tables. -/
theorem Query.never_null {db sel t d c} (q : Query) (hm : q.may t false = false)
    (hd : ∀ r ∈ db t, r d ≠ none) (ho : q.origin sel (fun _ _ => none) c = some (t, d)) :
    ∀ r ∈ q.eval db sel (fun _ => none), r c ≠ none :=
  fun r hr => q.good hd _ _ hm (fun _ _ h => by simp at h) r hr c ho

/-! ## The proof for relations

The same for one FROM, about the relation itself and not about its columns. The rules
for filters and for tables under `through` ask this too. -/

/-- The relations whose JOINs are selected. -/
def From.selected (sel : Sel) : From → List Nat
  | .one => []
  | .rel x _ => [x]
  | .join m _ l r _ => if keep sel m then l.selected sel ++ r.selected sel else l.selected sel

theorem From.selected_aliases {sel} : ∀ (f : From), ∀ x ∈ f.selected sel, x ∈ f.aliases
  | .one, x, h => by simp [From.selected] at h
  | .rel _ _, x, h => by simpa [From.selected, From.aliases, From.rels] using h
  | .join m k l r on, x, h => by
    have hl := l.selected_aliases (sel := sel) x
    have hr := r.selected_aliases (sel := sel) x
    simp only [From.aliases, From.rels, List.map_append, List.mem_append] at *
    simp only [From.selected] at h
    split at h
    · exact (List.mem_append.1 h).imp hl hr
    · exact .inl (hl h)

/-- A join only adds relations to a row. -/
theorem From.keeps {db sel x} : ∀ (f : From) (e : Env), e x ≠ none → ∀ a ∈ f.eval db sel e, a x ≠ none
  | .one, e, h, a, ha => by simp only [From.eval, List.mem_singleton] at ha; exact ha ▸ h
  | .rel y r, e, h, a, ha => by
    simp only [From.eval, List.mem_map] at ha
    obtain ⟨w, _, rfl⟩ := ha
    by_cases hx : x = y
    · simp [Whole.bind, hx]
    · simpa [Whole.bind, hx] using h
  | .join m k l r on, e, h, a, ha => by
    have hl := l.keeps (db := db) (sel := sel) e h
    simp only [From.eval] at ha
    split at ha
    · simp only [joined, List.mem_append, List.mem_flatMap] at ha
      rcases ha with ⟨b, hb, ha⟩ | ha
      · split at ha
        · simp only [List.mem_singleton] at ha; exact ha ▸ hl b hb
        · exact r.keeps b (hl b hb) a (List.mem_filter.1 ha).1
      · split at ha
        · exact r.keeps e h a (List.mem_filter.1 ha).1
        · simp at ha
    · exact hl a ha

/-- A relation that is joined and not nullable has a row in every row of the FROM. -/
theorem From.filled {db sel x} : ∀ (f : From) (e : Env), x ∈ f.selected sel → x ∉ f.nullable.map (·.1) →
    ∀ a ∈ f.eval db sel e, a x ≠ none
  | .one, _, h, _, _, _ => by simp [From.selected] at h
  | .rel y r, e, h, _, a, ha => by
    simp only [From.eval, List.mem_map] at ha
    obtain ⟨w, _, rfl⟩ := ha
    simp only [From.selected, List.mem_singleton] at h
    simp [Whole.bind, h]
  | .join m k l r on, e, h, hn, a, ha => by
    simp only [From.nullable, List.map_append, List.mem_append, not_or] at hn
    have hnl : x ∈ l.selected sel → keepsRight k = false ∧ x ∉ l.nullable.map (·.1) := fun hx => by
      cases hk : keepsRight k
      · exact ⟨rfl, by simpa [hk] using hn.1⟩
      · exact absurd (l.selected_aliases x hx) (by simpa [hk, From.aliases] using hn.1)
    have hnr : x ∈ r.selected sel → keepsLeft k = false ∧ x ∉ r.nullable.map (·.1) := fun hx => by
      cases hk : keepsLeft k
      · exact ⟨rfl, by simpa [hk] using hn.2⟩
      · exact absurd (r.selected_aliases x hx) (by simpa [hk, From.aliases] using hn.2)
    simp only [From.eval] at ha
    simp only [From.selected] at h
    split at ha
    · rename_i hsel
      simp only [hsel, ite_true, List.mem_append] at h
      simp only [joined, List.mem_append, List.mem_flatMap] at ha
      rcases h with h | h
      · have hl := l.filled (db := db) (sel := sel) e h (hnl h).2
        rcases ha with ⟨b, hb, ha⟩ | ha
        · split at ha
          · simp only [List.mem_singleton] at ha; exact ha ▸ hl b hb
          · exact r.keeps b (hl b hb) a (List.mem_filter.1 ha).1
        · simp [(hnl h).1] at ha
      · rcases ha with ⟨b, hb, ha⟩ | ha
        · simp only [(hnr h).1, Bool.false_and] at ha
          exact r.filled b h (hnr h).2 a (List.mem_filter.1 ha).1
        · split at ha
          · exact r.filled e h (hnr h).2 a (List.mem_filter.1 ha).1
          · simp at ha
    · rename_i hsel
      simp only [hsel] at h
      exact l.filled e h (hnl h).2 a ha

/-! ## The analysis is exact for one join

It is not only cautious: both sides of each kind of join are flagged for a reason. -/

def pairs (k : Kind) (a b : List Row) : List (Bool × Bool) :=
  ((From.join none k (.rel 0 (.table 0)) (.rel 1 (.table 1)) (.mk (fun _ _ => .t) .nil)).eval
    (fun t => if t = 0 then a else b) (fun _ => false) (fun _ => none)).map fun e => ((e 0).isNone, (e 1).isNone)

theorem flagged_for_a_reason (r : Row) :
    pairs .left [r] [] = [(false, true)] ∧ pairs .right [] [r] = [(true, false)] ∧
    pairs .full [r] [] = [(false, true)] ∧ pairs .full [] [r] = [(true, false)] := by
  refine ⟨?_, ?_, ?_, ?_⟩ <;> rfl

end Nulls
