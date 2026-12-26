import Spec
/-! A model of whole queries: joins, subqueries, common table expressions (read
as the subquery they name), UNION and the like. A row maps columns to values;
`none` is NULL, and column 0 is the one that `require` lists. -/
namespace Whole
open Spec Classical

abbrev Row := Nat → Option Nat
/-- The current row of every alias; `none` if an outer join found nothing. -/
abbrev Env := Nat → Option Row
abbrev Db := Nat → List Row

inductive Kind | inner | left | right | full deriving DecidableEq, Repr
/-- `UNION`, `INTERSECT` and `EXCEPT`. -/
inductive SetOp | union | inter | except deriving DecidableEq, Repr
/-- What a SELECT makes of the rows that WHERE keeps, each with the results of
the subqueries in the select list. `each`: one row for each, of which DISTINCT,
LIMIT and the like pick some. `all`: anything, such as aggregates. -/
inductive Post
  | each (f : Env → List (List Row) → Row) (pick : List Row → List Nat)
  | all (f : Env → List (Env × List (List Row)) → List Row)

mutual
inductive Cond
  | org (x : Nat)                    -- x.org = :org
  | same (x y : Nat)                 -- x.org = y.org
  | base (f : Env → V)               -- anything else without a subquery
  | list (op : Op) (l : Conds)       -- AND, OR
  | any (p : Env → Row → V) (q : Query)  -- EXISTS (q), a IN (q)
  | fn (f : Env → List V → List (List Row) → V) (l : Conds) (qs : Queries)  -- NOT, CASE, NOT IN (q), a > (q), ...
inductive Conds
  | nil
  | cons (m : Mark) (c : Cond) (l : Conds)
inductive Queries
  | nil
  | cons (q : Query) (l : Queries)
inductive Rel
  | table (t : Nat)
  | sub (q : Query)
/-- The relations of a FROM clause; the first is an inner join ON TRUE. -/
inductive Joins
  | nil
  | cons (m : Mark) (k : Kind) (x : Nat) (r : Rel) (on : Cond) (js : Joins)
inductive Query
  | select (js : Joins) (wh : Cond) (cols : Queries) (post : Post)
  | set (op : SetOp) (a b : Query)
end

def Joins.aliases : Joins → List Nat
  | .nil => []
  | .cons _ _ x _ _ js => x :: js.aliases

/-- `e` with the aliases of a new SELECT, which have no row yet. -/
def enter (own : List Nat) (e : Env) : Env := fun y => if y ∈ own then none else e y
def bind (e : Env) (x : Nat) (r : Row) : Env := fun y => if y = x then some r else e y

/-- `x.org`. -/
def orgOf (e : Env) (x : Nat) : Option Nat := (e x).bind (· 0)
def eqV : Option Nat → Option Nat → V
  | some a, some b => if a = b then .t else .f
  | _, _ => .u

def isInner : Kind → Bool | .inner | .left => true | _ => false
def keepsLeft : Kind → Bool | .left | .full => true | _ => false
def keepsRight : Kind → Bool | .right | .full => true | _ => false

/-- One join. `rows` are those of the new relation, `ok` is its ON. -/
noncomputable def step (k : Kind) (x : Nat) (e0 : Env) (rows : Env → List Row) (ok : Env → V) (envs : List Env) : List Env :=
  envs.flatMap (fun e =>
    let m := ((rows e).filter fun r => ok (bind e x r) = .t).map (bind e x)
    if keepsLeft k = true ∧ m = [] then [e] else m) ++
  if keepsRight k = true then
    ((rows e0).filter fun r => ∀ e ∈ envs, ok (bind e x r) ≠ .t).map (bind e0 x)
  else []

def runPost (e : Env) (l : List (Env × List (List Row))) : Post → List Row
  | .each f pick => let rows := l.map fun p => f p.1 p.2; (pick rows).filterMap (rows[·]?)
  | .all f => f e l

noncomputable def runSet : SetOp → List Row → List Row → List Row
  | .union, a, b => a ++ b
  | .inter, a, b => a.filter (· ∈ b)
  | .except, a, b => a.filter (· ∉ b)

mutual
/-- `o` is the value of `:org`. -/
noncomputable def Cond.eval (db : Db) (on : Sel) (o : Nat) (e : Env) : Cond → V
  | .org x => eqV (orgOf e x) (some o)
  | .same x y => eqV (orgOf e x) (orgOf e y)
  | .base f => f e
  | .list op l => l.fold db on o e op
  | .any p q => ((q.eval db on o e).map (p e)).foldr V.or .f
  | .fn f l qs => f e (l.evals db on o e) (qs.evals db on o e)
noncomputable def Conds.fold (db : Db) (on : Sel) (o : Nat) (e : Env) (op : Op) : Conds → V
  | .nil => unit op
  | .cons m c l => if keep on m then op.app (c.eval db on o e) (l.fold db on o e op) else l.fold db on o e op
noncomputable def Conds.evals (db : Db) (on : Sel) (o : Nat) (e : Env) : Conds → List V
  | .nil => []
  | .cons _ c l => c.eval db on o e :: l.evals db on o e
noncomputable def Queries.evals (db : Db) (on : Sel) (o : Nat) (e : Env) : Queries → List (List Row)
  | .nil => []
  | .cons q l => q.eval db on o e :: l.evals db on o e
noncomputable def Rel.eval (db : Db) (on : Sel) (o : Nat) (e : Env) : Rel → List Row
  | .table t => db t
  | .sub q => q.eval db on o e
noncomputable def Joins.run (db : Db) (on : Sel) (o : Nat) (e0 : Env) : Joins → List Env → List Env
  | .nil, envs => envs
  | .cons m k x r c js, envs =>
    js.run db on o e0 (if keep on m then
      step k x e0 (fun e => r.eval db on o e) (fun e => c.eval db on o e) envs else envs)
noncomputable def Query.eval (db : Db) (on : Sel) (o : Nat) (e : Env) : Query → List Row
  | .select js wh cols post =>
    let e0 := enter js.aliases e
    let kept := (js.run db on o e0 [e0]).filter fun e => wh.eval db on o e = .t
    runPost e (kept.map fun e => (e, cols.evals db on o e)) post
  | .set op a b => runSet op (a.eval db on o e) (b.eval db on o e)
end

/-! ## G7: rows of other tenants -/

/-- `x.org` equals the parameter (`none`) or the column of another table. -/
abbrev Fact := Nat × Option Nat

/-- The facts that an unmarked condition of an AND shows. -/
def Cond.fact : Cond → List Fact
  | .org x => [(x, none)]
  | .same x y => [(x, some y), (y, some x)]
  | _ => []
def Conds.facts : Conds → List Fact
  | .nil => []
  | .cons none c l => c.fact ++ l.facts
  | .cons (some _) _ l => l.facts
def Cond.facts : Cond → List Fact
  | .list .and l => l.facts
  | c => c.fact

/-- An ON filters the relation that it joins, unless RIGHT or FULL keeps it. -/
def Joins.facts : Joins → List Fact
  | .nil => []
  | .cons _ k x _ on js => (if isInner k then on.facts.filter (·.1 = x) else []) ++ js.facts

/-- One round of drawing conclusions. -/
def closeStep (fs : List Fact) (ok : List Nat) : List Nat :=
  ok ++ (fs.filter fun f => match f.2 with | none => true | some y => ok.contains y).map (·.1)
def close (fs : List Fact) : Nat → List Nat → List Nat
  | 0, ok => ok
  | n+1, ok => close fs n (closeStep fs ok)

/-- Aliases of listed tables. -/
def Joins.listed (ls : Nat → Bool) : Joins → List Nat
  | .nil => []
  | .cons _ _ x (.table t) _ js => if ls t then x :: js.listed ls else js.listed ls
  | .cons _ _ _ (.sub _) _ js => js.listed ls

/-- What is known in a SELECT: `outer` holds the aliases around it that are
known to be filtered. Only listed tables have the column. -/
def known (ls : Nat → Bool) (outer : List Nat) (js : Joins) (wh : Cond) : List Nat :=
  let own := js.listed ls
  let up := outer.filter (!js.aliases.contains ·)
  let fs := (wh.facts ++ js.facts).filter fun f => own.contains f.1 &&
    match f.2 with | none => true | some y => own.contains y || up.contains y
  close fs fs.length up

mutual
/-- The rule G7. -/
def Cond.g7 (ls : Nat → Bool) (ok : List Nat) : Cond → Bool
  | .org _ | .same _ _ | .base _ => true
  | .list _ l => l.g7 ls ok
  | .any _ q => q.g7 ls ok
  | .fn _ l qs => l.g7 ls ok && qs.g7 ls ok
def Conds.g7 (ls : Nat → Bool) (ok : List Nat) : Conds → Bool
  | .nil => true
  | .cons _ c l => c.g7 ls ok && l.g7 ls ok
def Queries.g7 (ls : Nat → Bool) (ok : List Nat) : Queries → Bool
  | .nil => true
  | .cons q l => q.g7 ls ok && l.g7 ls ok
def Rel.g7 (ls : Nat → Bool) (ok : List Nat) : Rel → Bool
  | .table _ => true
  | .sub q => q.g7 ls ok
def Joins.g7 (ls : Nat → Bool) (ok : List Nat) : Joins → Bool
  | .nil => true
  | .cons _ _ _ r on js => r.g7 ls ok && on.g7 ls ok && js.g7 ls ok
def Query.g7 (ls : Nat → Bool) (outer : List Nat) : Query → Bool
  | .select js wh cols _ =>
    let ok := known ls outer js wh
    decide js.aliases.Nodup && (js.listed ls).all ok.contains &&
      js.g7 ls ok && wh.g7 ls ok && cols.g7 ls ok
  | .set _ a b => a.g7 ls outer && b.g7 ls outer
end

/-- The database without the rows of others in the listed tables. -/
def only (ls : Nat → Bool) (o : Nat) (db : Db) : Db :=
  fun t => if ls t then (db t).filter (· 0 = some o) else db t


/-- The rows of listed tables in `e` belong to `o`, as far as `ok` says. -/
def Safe (o : Nat) (ok : List Nat) (e : Env) : Prop := ∀ y ∈ ok, e y ≠ none → orgOf e y = some o

def Holds (o : Nat) (e : Env) (f : Fact) : Prop :=
  match f.2 with
  | none => orgOf e f.1 = some o
  | some y => ∃ v, orgOf e f.1 = some v ∧ orgOf e y = some v

theorem eqV_t {a b : Option Nat} (h : eqV a b = .t) : ∃ v, a = some v ∧ b = some v := by
  cases a <;> cases b <;> simp [eqV] at h
  exact ⟨_, rfl, by rw [h]⟩

theorem orgOf_none {e : Env} {x} (h : e x = none) : orgOf e x = none := by simp [orgOf, h]
theorem bind_same (e : Env) (x r) : bind e x r x = some r := by simp [bind]
theorem bind_ne (e : Env) {x y} (r) (h : y ≠ x) : bind e x r y = e y := by simp [bind, h]
theorem org_same (e : Env) (x r) : orgOf (bind e x r) x = r 0 := by simp [orgOf, bind]
theorem org_ne (e : Env) {x y} (r) (h : y ≠ x) : orgOf (bind e x r) y = orgOf e y := by
  simp [orgOf, bind, h]

theorem Cond.fact_holds {db on o e} (c : Cond) (h : c.eval db on o e = .t) :
    ∀ f ∈ c.fact, Holds o e f := by
  cases c <;> simp [Cond.fact, Holds]
  · simp only [Cond.eval] at h; obtain ⟨v, h1, h2⟩ := eqV_t h; simp_all
  · simp only [Cond.eval] at h; obtain ⟨v, h1, h2⟩ := eqV_t h; exact ⟨⟨v, h1, h2⟩, ⟨v, h2, h1⟩⟩

theorem Conds.facts_hold {db on o e} : ∀ (l : Conds), l.fold db on o e .and = .t →
    ∀ f ∈ l.facts, Holds o e f
  | .nil, _, f, hf => by simp [Conds.facts] at hf
  | .cons none c l, h, f, hf => by
    simp only [Conds.fold, keep, ite_true, Op.app] at h
    simp only [Conds.facts, List.mem_append] at hf
    cases hf with
    | inl hf => exact c.fact_holds (and_t h).1 f hf
    | inr hf => exact Conds.facts_hold l (and_t h).2 f hf
  | .cons (some i) c l, h, f, hf => by
    simp only [Conds.fold, keep, Op.app] at h
    refine Conds.facts_hold (db := db) (on := on) l ?_ f hf
    cases hi : on i <;> simp [hi] at h
    · exact h
    · exact (and_t h).2

theorem Cond.facts_hold {db on o e} (c : Cond) (h : c.eval db on o e = .t) :
    ∀ f ∈ c.facts, Holds o e f := by
  cases c with
  | list op l =>
    cases op with
    | and => exact l.facts_hold (by simpa [Cond.eval] using h)
    | or => simp [Cond.facts, Cond.fact]
  | _ => exact Cond.fact_holds _ h

/-! ### Drawing conclusions is sound -/

theorem close_sub (fs) : ∀ n ok, ∀ y ∈ ok, y ∈ close fs n ok
  | 0, _, _, h => h
  | n+1, ok, y, h => close_sub fs n _ y (by simp [closeStep, h])

theorem close_sound {fs : List Fact} {P : Nat → Prop} : ∀ n ok, (∀ y ∈ ok, P y) →
    (∀ f ∈ fs, (f.2 = none ∨ ∃ y ∈ close fs n ok, f.2 = some y ∧ P y) → P f.1) →
    ∀ y ∈ close fs n ok, P y
  | 0, _, h, _ => h
  | n+1, ok, h, hf => by
    refine close_sound n (closeStep fs ok) ?_ hf
    intro y hy
    simp only [closeStep, List.mem_append, List.mem_map, List.mem_filter] at hy
    rcases hy with hy | ⟨f, ⟨hm, hs⟩, rfl⟩
    · exact h y hy
    · refine hf f hm ?_
      cases h2 : f.2 with
      | none => exact .inl rfl
      | some y =>
        rw [h2] at hs
        have hy : y ∈ ok := by simpa using hs
        exact .inr ⟨y, close_sub fs (n+1) ok y hy, rfl, h y hy⟩

/-! ### One join -/

theorem filter_flatMap {α β} (p : β → Bool) (f : α → List β) (l : List α) :
    (l.flatMap f).filter p = l.flatMap fun a => (f a).filter p := by
  induction l with
  | nil => rfl
  | cons a l ih => simp [List.flatMap_cons, ih]

theorem flatMap_filter {α β} (q : α → Bool) (f : α → List β) (l : List α)
    (h : ∀ a ∈ l, q a = false → f a = []) : l.flatMap f = (l.filter q).flatMap f := by
  induction l with
  | nil => rfl
  | cons a l ih =>
    have ih := ih fun b hb => h b (by simp [hb])
    cases ha : q a
    · simp [List.flatMap_cons, ha, h a (by simp) ha, ih]
    · simp [List.flatMap_cons, ha, ih]

theorem flatMap_congr' {α β} {f g : α → List β} {l : List α} (h : ∀ a ∈ l, f a = g a) :
    l.flatMap f = l.flatMap g := by
  induction l with
  | nil => rfl
  | cons a l ih =>
    simp [List.flatMap_cons, h a (by simp), ih fun b hb => h b (by simp [hb])]

/-- Two lists agree on the elements that matter. -/
def Agree (G : Env → Prop) (l l' : List Env) : Prop :=
  l.filter (fun e => decide (G e)) = l'.filter (fun e => decide (G e))

theorem Agree.and {G G' : Env → Prop} {l l'} (h : Agree G l l') (i : ∀ e, G' e → G e) : Agree G' l l' := by
  have : ∀ l : List Env, l.filter (fun e => decide (G' e)) =
      (l.filter (fun e => decide (G e))).filter (fun e => decide (G' e)) := by
    intro l; rw [List.filter_filter]; congr; funext e
    by_cases h : G' e <;> simp [h]; exact i e h
  unfold Agree; rw [this l, this l', h]

/-- The rows that matter: those in which the tables that WHERE filters (`S`)
have a row of `o`, as far as they are joined (`J`). -/
def Good (o : Nat) (S : Nat → Prop) (J : List Nat) (e : Env) : Prop :=
  ∀ y ∈ J, S y → orgOf e y = some o

theorem Good.bind {o S J e x r} (hx : x ∉ J) :
    Good o S (x :: J) (bind e x r) ↔ (S x → r 0 = some o) ∧ Good o S J e := by
  constructor
  · intro h
    refine ⟨fun hs => ?_, fun y hy hs => ?_⟩
    · have := h x (by simp) hs; rwa [org_same] at this
    · have := h y (by simp [hy]) hs
      rwa [org_ne _ _ (by rintro rfl; exact hx hy)] at this
  · rintro ⟨h1, h2⟩ y hy hs
    by_cases hyx : y = x
    · subst hyx; rw [org_same]; exact h1 hs
    · rw [org_ne _ _ hyx]; exact h2 y (by simpa [hyx] using hy) hs

/-- `rows0` has only the rows with `q`. The results of a join agree on what
matters if they did before and every row that matters has `q`. -/
theorem step_agree {k x o S J e0 rows rows0 ok ok0 envs envs'} {q : Row → Prop} (hx : x ∉ J)
    (hG : Agree (Good o S J) envs envs')
    (hnone : ∀ e ∈ envs, e x = none) (h0 : ∀ y ∈ J, e0 y = none)
    (hrows : ∀ e, e = e0 ∨ (e ∈ envs ∧ Good o S J e) → rows0 e = (rows e).filter fun r => decide (q r))
    (hok : ∀ e ∈ envs, Good o S J e → ∀ r, q r → ok (bind e x r) = ok0 (bind e x r))
    (hq : ∀ e ∈ envs, Good o S J e → ∀ r, ok (bind e x r) = .t → (S x → r 0 = some o) → q r)
    (hq0 : keepsRight k = true → ∀ r, Good o S (x :: J) (bind e0 x r) → q r) :
    Agree (Good o S (x :: J)) (step k x e0 rows ok envs) (step k x e0 rows0 ok0 envs') := by
  unfold Agree step
  rw [List.filter_append, List.filter_append]
  congr 1
  · -- pairs, and rows of the left side that found nothing
    rw [filter_flatMap, filter_flatMap]
    have bad : ∀ (rows : Env → List Row) (ok : Env → V) (e : Env), decide (Good o S J e) = false →
        ((if keepsLeft k = true ∧ ((rows e).filter fun r => ok (bind e x r) = .t).map (bind e x) = [] then [e]
          else ((rows e).filter fun r => ok (bind e x r) = .t).map (bind e x)).filter
            fun e => decide (Good o S (x :: J) e)) = [] := by
      intro rows ok e he
      have he : ¬ Good o S J e := by simpa using he
      split
      · simp; exact fun h => he fun y hy => h y (by simp [hy])
      · simp only [List.filter_eq_nil_iff, List.mem_map]
        rintro _ ⟨r, _, rfl⟩
        simp only [decide_eq_true_eq]
        exact fun h => he ((Good.bind hx).1 h).2
    rw [flatMap_filter (fun e => decide (Good o S J e)) _ envs fun e _ he => bad rows ok e he,
      flatMap_filter (fun e => decide (Good o S J e)) _ envs' fun e _ he => bad rows0 ok0 e he]
    unfold Agree at hG
    rw [← hG]
    refine flatMap_congr' fun e he => ?_
    obtain ⟨hm, hg⟩ : e ∈ envs ∧ Good o S J e := by simpa using he
    rw [hrows e (.inr ⟨hm, hg⟩)]
    by_cases hs : S x
    · -- a row without x does not matter
      have drop : ∀ m : List Env, ((if keepsLeft k = true ∧ m = [] then [e] else m).filter
          fun e => decide (Good o S (x :: J) e)) = m.filter fun e => decide (Good o S (x :: J) e) := by
        intro m
        split
        · rename_i h
          rw [h.2]
          have : ¬ Good o S (x :: J) e := fun h => by
            have := h x (by simp) hs
            simp [orgOf_none (hnone e hm)] at this
          simp [this]
        · rfl
      rw [drop, drop, List.filter_map, List.filter_map, List.filter_filter, List.filter_filter, List.filter_filter]
      congr 1
      refine List.filter_congr fun r _ => ?_
      simp only [Function.comp, Good.bind hx]
      by_cases ho : r 0 = some o
      · by_cases hk : ok (bind e x r) = .t
        · have hr := hq e hm hg r hk fun _ => ho
          simp [ho, hk, hr, ← hok e hm hg r hr]
        · by_cases hr : q r
          · simp [hk, hr, ← hok e hm hg r hr]
          · simp [hk, hr]
      · simp [ho, hs]
    · have : ((rows e).filter fun r => ok (bind e x r) = .t) =
          (((rows e).filter fun r => decide (q r)).filter fun r => ok0 (bind e x r) = .t) := by
        rw [List.filter_filter]
        refine List.filter_congr fun r _ => ?_
        by_cases hk : ok (bind e x r) = .t
        · have hr := hq e hm hg r hk fun h => absurd h hs
          simp [hk, hr, ← hok e hm hg r hr]
        · by_cases hr : q r
          · simp [hk, hr, ← hok e hm hg r hr]
          · simp [hk, hr]
      rw [this]
  · -- rows of the right side that found nothing
    split
    · rename_i hk
      rw [hrows e0 (.inl rfl), List.filter_map, List.filter_map, List.filter_filter, List.filter_filter, List.filter_filter]
      congr 1
      refine List.filter_congr fun r _ => ?_
      by_cases hg : Good o S (x :: J) (bind e0 x r)
      · have hr := hq0 hk r hg
        -- nothing joined so far matters, so the lists are equal
        have all : ∀ e, Good o S J e := fun e y hy hs => by
          have := ((Good.bind hx).1 hg).2 y hy hs
          simp [orgOf_none (h0 y hy)] at this
        have same : envs = envs' := by
          have := hG
          unfold Agree at this
          rwa [List.filter_eq_self.2 (by simp [all]), List.filter_eq_self.2 (by simp [all])] at this
        subst same
        have : (∀ e ∈ envs, ok (bind e x r) ≠ .t) ↔ (∀ e ∈ envs, ok0 (bind e x r) ≠ .t) :=
          forall_congr' fun e => forall_congr' fun he => by rw [hok e he (all e) r hr]
        simp [hg, hr, this]
      · simp [hg]
    · rfl

/-! ### All joins of a SELECT -/

/-- What holds for every row after the aliases `J` have been joined: `own` are
all aliases of the SELECT and `fs` the facts of its ONs. -/
structure Stage (o : Nat) (own : List Nat) (e0 : Env) (fs : List Fact) (J : List Nat) (e : Env) : Prop where
  later : ∀ y ∈ own, y ∉ J → e y = none
  outer : ∀ y, y ∉ own → e y = e0 y
  facts : ∀ f ∈ fs, e f.1 = none ∨ Holds o e f

theorem Joins.facts_own : ∀ (js : Joins), ∀ f ∈ js.facts, f.1 ∈ js.aliases
  | .nil, f, h => by simp [Joins.facts] at h
  | .cons m k x r on js, f, h => by
    simp only [Joins.facts, List.mem_append] at h
    rcases h with h | h
    · split at h <;> simp at h
      simp [Joins.aliases, h.2]
    · simp [Joins.aliases, Joins.facts_own js f h]

/-- A fact about joined aliases stays true when `x` is joined. -/
theorem Holds.bind {o e x r} {f : Fact} (hx : e x = none) (hf : f.1 ≠ x) (h : Holds o e f) :
    Holds o (bind e x r) f := by
  obtain ⟨a, s⟩ := f
  cases s with
  | none => simp only [Holds] at *; rwa [org_ne _ _ hf]
  | some y =>
    simp only [Holds] at *
    obtain ⟨v, h1, h2⟩ := h
    have hy : y ≠ x := by rintro rfl; simp [orgOf_none hx] at h2
    exact ⟨v, by rwa [org_ne _ _ hf], by rwa [org_ne _ _ hy]⟩

/-- The facts of `fs` that are about `x` come from the ON `ok` of an inner or
left join. -/
def From (o : Nat) (fs : List Fact) (k : Kind) (x : Nat) (ok : Env → V) : Prop :=
  ∀ f ∈ fs, f.1 = x → isInner k = true ∧ ∀ e, ok e = .t → Holds o e f

theorem Stage.pair {o own e0 fs J k x ok e r} (hs : Stage o own e0 fs J e) (hx : x ∉ J) (ho : x ∈ own)
    (hf : From o fs k x ok) (h : ok (bind e x r) = .t) : Stage o own e0 fs (x :: J) (bind e x r) := by
  refine ⟨fun y hy hn => ?_, fun y hy => ?_, fun f hm => ?_⟩
  · have hyx : y ≠ x := by rintro rfl; simp at hn
    rw [bind_ne _ _ hyx]; exact hs.later y hy (by simp at hn; exact hn.2)
  · rw [bind_ne _ _ (by rintro rfl; exact hy ho)]; exact hs.outer y hy
  · by_cases hfx : f.1 = x
    · exact .inr ((hf f hm hfx).2 _ h)
    · rw [bind_ne _ _ hfx]
      exact (hs.facts f hm).imp id (Holds.bind (hs.later x ho hx) hfx)

theorem Stage.skip {o own e0 fs J x e} (hs : Stage o own e0 fs J e) : Stage o own e0 fs (x :: J) e :=
  ⟨fun y hy hn => hs.later y hy (by simp at hn; exact hn.2), hs.outer, hs.facts⟩

theorem Stage.alone {o own e0 fs J k x ok r} (h0 : ∀ y ∈ own, e0 y = none) (ho : x ∈ own)
    (hown : ∀ f ∈ fs, f.1 ∈ own) (hf : From o fs k x ok) (hk : keepsRight k = true) :
    Stage o own e0 fs (x :: J) (bind e0 x r) := by
  refine ⟨fun y hy hn => ?_, fun y hy => ?_, fun f hm => ?_⟩
  · have hyx : y ≠ x := by rintro rfl; simp at hn
    rw [bind_ne _ _ hyx]; exact h0 y hy
  · rw [bind_ne _ _ (by rintro rfl; exact hy ho)]
  · by_cases hfx : f.1 = x
    · have := (hf f hm hfx).1
      cases k <;> simp [isInner, keepsRight] at this hk
    · rw [bind_ne _ _ hfx]; exact .inl (h0 _ (hown f hm))

theorem Stage.step {o own e0 fs J k x rows ok envs} (h0 : ∀ y ∈ own, e0 y = none) (hx : x ∉ J)
    (ho : x ∈ own) (hown : ∀ f ∈ fs, f.1 ∈ own) (hf : From o fs k x ok)
    (hs : ∀ e ∈ envs, Stage o own e0 fs J e) :
    ∀ e ∈ step k x e0 rows ok envs, Stage o own e0 fs (x :: J) e := by
  intro e he
  simp only [Whole.step, List.mem_append, List.mem_flatMap] at he
  rcases he with ⟨a, ha, he⟩ | he
  · split at he
    · simp at he; subst he; exact (hs e ha).skip
    · simp only [List.mem_map, List.mem_filter, decide_eq_true_eq] at he
      obtain ⟨r, ⟨_, hr⟩, rfl⟩ := he
      exact (hs a ha).pair hx ho hf hr
  · split at he
    · rename_i hk
      simp only [List.mem_map] at he
      obtain ⟨r, _, rfl⟩ := he
      exact Stage.alone h0 ho hown hf hk
    · simp at he

/-- The facts of the joins that are still to come belong to them. -/
def Ahead (fs : List Fact) (js : Joins) : Prop := ∀ f ∈ fs, f.1 ∈ js.aliases → f ∈ js.facts

theorem Ahead.from {o fs m k x r on js db sel} (h : Ahead fs (.cons m k x r on js))
    (hn : (Joins.cons m k x r on js).aliases.Nodup) :
    From o fs k x (fun e => on.eval db sel o e) ∧ Ahead fs js := by
  simp only [Joins.aliases, List.nodup_cons] at hn
  have key : ∀ f ∈ fs, f.1 = x → isInner k = true ∧ f ∈ on.facts := by
    intro f hf hx
    have := h f hf (by simp [Joins.aliases, hx])
    simp only [Joins.facts, List.mem_append] at this
    rcases this with h | h
    · split at h <;> simp at h
      rename_i hk; exact ⟨hk, h.1⟩
    · exact absurd (hx ▸ js.facts_own f h) hn.1
  refine ⟨fun f hf hx => ⟨(key f hf hx).1, fun e he => on.facts_hold he f (key f hf hx).2⟩, fun f hf hj => ?_⟩
  have := h f hf (by simp [Joins.aliases, hj])
  simp only [Joins.facts, List.mem_append] at this
  rcases this with h | h
  · split at h <;> simp at h
    exact absurd (h.2 ▸ hj) hn.1
  · exact h

/-- Every row of the joins satisfies the facts of their ONs. -/
theorem Joins.stage {db sel o own e0 fs} (h0 : ∀ y ∈ own, e0 y = none) (hown : ∀ f ∈ fs, f.1 ∈ own) :
    ∀ (js : Joins) (J : List Nat) (envs : List Env), js.aliases.Nodup → (∀ x ∈ js.aliases, x ∉ J ∧ x ∈ own) →
      Ahead fs js → (∀ e ∈ envs, Stage o own e0 fs J e) →
      ∀ e ∈ js.run db sel o e0 envs, Stage o own e0 fs (js.aliases.reverse ++ J) e
  | .nil, J, envs, _, _, _, hs => by simpa [Joins.run, Joins.aliases] using hs
  | .cons m k x r on js, J, envs, hn, hj, ha, hs => by
    have hf := Ahead.from (o := o) (db := db) (sel := sel) ha hn
    simp only [Joins.aliases, List.nodup_cons] at hn
    have hx := hj x (by simp [Joins.aliases])
    have := Joins.stage (db := db) (sel := sel) h0 hown js (x :: J) (if keep sel m then
      Whole.step k x e0 (fun e => r.eval db sel o e) (fun e => on.eval db sel o e) envs else envs) hn.2
      (fun y hy => ⟨by
        have := hj y (by simp [Joins.aliases, hy])
        simp only [List.mem_cons, not_or]
        exact ⟨by rintro rfl; exact hn.1 hy, this.1⟩, (hj y (by simp [Joins.aliases, hy])).2⟩) hf.2 (by
        split
        · exact Stage.step h0 hx.1 hx.2 hown hf.1 hs
        · exact fun e he => (hs e he).skip)
    simpa [Joins.run, Joins.aliases] using this

/-! ### The theorem -/

/-- What the relation of a join shows of a row, for it to stay. -/
def Rel.mine (ls : Nat → Bool) (o : Nat) (r : Row) : Rel → Prop
  | .table t => ls t = true → r 0 = some o
  | .sub _ => True

theorem Joins.listed_own {ls} : ∀ (js : Joins), ∀ x ∈ js.listed ls, x ∈ js.aliases
  | .nil, x, h => by simp [Joins.listed] at h
  | .cons m k y (.table t) on js, x, h => by
    simp only [Joins.listed] at h
    split at h
    · simp only [List.mem_cons] at h
      rcases h with h | h
      · simp [Joins.aliases, h]
      · simp [Joins.aliases, js.listed_own x h]
    · simp [Joins.aliases, js.listed_own x h]
  | .cons m k y (.sub q) on js, x, h => by
    simp only [Joins.listed] at h
    simp [Joins.aliases, js.listed_own x h]

/-- The part of `known` that WHERE is responsible for. -/
def Wanted (K : List Nat) (wh : Cond) (y : Nat) : Prop :=
  ∃ f ∈ wh.facts, f.1 = y ∧ (f.2 = none ∨ ∃ z ∈ K, f.2 = some z)

theorem and_left {a b : Bool} (h : (a && b) = true) : a = true := by cases a <;> simp_all

theorem known_own {ls outer js wh} : ∀ x ∈ known ls outer js wh, x ∈ js.aliases → x ∈ js.listed ls := by
  have : ∀ x ∈ known ls outer js wh, x ∈ js.listed ls ∨ x ∉ js.aliases := by
    unfold known
    refine close_sound _ _ (fun y hy => ?_) (fun f hf _ => ?_)
    · simp at hy; exact .inr hy.2
    · exact .inl (List.contains_iff_mem.1 (and_left (List.mem_filter.1 hf).2))
  exact fun x hx ho => (this x hx).resolve_right (fun h => h ho)

/-- Where the facts hold, or their aliases have no row, `known` is right. -/
theorem known_safe {ls outer js wh o e e1} (ho : Safe o outer e1)
    (hout : ∀ y, y ∉ js.aliases → e y = e1 y)
    (hw : ∀ f ∈ wh.facts, f.1 ∈ js.aliases → (f.2 = none ∨ ∃ z ∈ known ls outer js wh, f.2 = some z) →
      e f.1 = none ∨ orgOf e f.1 = some o ∨ Holds o e f)
    (hj : ∀ f ∈ js.facts, e f.1 = none ∨ Holds o e f) :
    Safe o (known ls outer js wh) e := by
  unfold known at *
  refine close_sound (P := fun y => e y ≠ none → orgOf e y = some o) _ _ (fun y hy => ?_) (fun f hf hsrc => ?_)
  · simp at hy
    intro hne
    have := ho y hy.1 (by rwa [← hout y hy.2])
    simpa [orgOf, hout y hy.2] using this
  · intro hne
    have fin : Holds o e f → orgOf e f.1 = some o := by
      intro h
      rcases hsrc with h2 | ⟨z, _, h2, hz⟩
      · simpa [Holds, h2] using h
      · simp only [Holds, h2] at h
        obtain ⟨v, h1, h3⟩ := h
        rw [h1, ← h3]
        exact hz fun hn => by simp [orgOf_none hn] at h3
    simp only [List.mem_filter, List.mem_append] at hf
    rcases hf.1 with h | h
    · have := hw f h (js.listed_own _ (List.contains_iff_mem.1 (and_left hf.2))) (hsrc.imp id fun ⟨z, hz, h2, _⟩ => ⟨z, hz, h2⟩)
      rcases this with h | h | h
      · exact absurd h hne
      · exact h
      · exact fin h
    · exact fin ((hj f h).resolve_left hne)

theorem filter_agree {G : Env → Prop} {L L0 : List Env} {p p0 : Env → Bool} (h : Agree G L L0)
    (hp : ∀ e ∈ L, p e = true → G e) (hp0 : ∀ e ∈ L0, p0 e = true → G e)
    (he : ∀ e ∈ L, G e → p e = p0 e) : L.filter p = L0.filter p0 := by
  have cut : ∀ (L : List Env) (p : Env → Bool), (∀ e ∈ L, p e = true → G e) →
      L.filter p = (L.filter fun e => decide (G e)).filter p := by
    intro L p hp
    rw [List.filter_filter]
    refine List.filter_congr fun e he => ?_
    cases h : p e <;> simp
    exact hp e he h
  rw [cut L p hp, cut L0 p0 hp0, ← h]
  refine List.filter_congr fun e hm => ?_
  simp at hm
  exact he e hm.1 hm.2

mutual
theorem Cond.same_result {ls db on o ok e} (hs : Safe o ok e) : ∀ c : Cond, c.g7 ls ok = true →
    c.eval db on o e = c.eval (only ls o db) on o e
  | .org _, _ | .same _ _, _ | .base _, _ => by simp [Cond.eval]
  | .list op l, h => by simp only [Cond.eval]; exact l.same_fold hs op (by simpa [Cond.g7] using h)
  | .any p q, h => by simp only [Cond.eval]; rw [q.same_result hs (by simpa [Cond.g7] using h)]
  | .fn f l qs, h => by
    simp only [Cond.g7, Bool.and_eq_true] at h
    simp only [Cond.eval]; rw [l.same_evals hs h.1, qs.same_evals hs h.2]
theorem Conds.same_fold {ls db on o ok e} (hs : Safe o ok e) (op : Op) : ∀ l : Conds, l.g7 ls ok = true →
    l.fold db on o e op = l.fold (only ls o db) on o e op
  | .nil, _ => rfl
  | .cons m c l, h => by
    simp only [Conds.g7, Bool.and_eq_true] at h
    simp only [Conds.fold]; rw [c.same_result hs h.1, l.same_fold hs op h.2]
theorem Conds.same_evals {ls db on o ok e} (hs : Safe o ok e) : ∀ l : Conds, l.g7 ls ok = true →
    l.evals db on o e = l.evals (only ls o db) on o e
  | .nil, _ => rfl
  | .cons m c l, h => by
    simp only [Conds.g7, Bool.and_eq_true] at h
    simp only [Conds.evals]; rw [c.same_result hs h.1, l.same_evals hs h.2]
theorem Queries.same_evals {ls db on o ok e} (hs : Safe o ok e) : ∀ l : Queries, l.g7 ls ok = true →
    l.evals db on o e = l.evals (only ls o db) on o e
  | .nil, _ => rfl
  | .cons q l, h => by
    simp only [Queries.g7, Bool.and_eq_true] at h
    simp only [Queries.evals]; rw [q.same_result hs h.1, l.same_evals hs h.2]
theorem Rel.same_rows {ls db on o ok e} (hs : Safe o ok e) : ∀ r : Rel, r.g7 ls ok = true →
    r.eval (only ls o db) on o e = (r.eval db on o e).filter fun w => decide (r.mine ls o w)
  | .table t, _ => by
    simp only [Rel.eval, only]
    split
    · rename_i h; simp [Rel.mine, h]
    · rename_i h; exact (List.filter_eq_self.2 fun w _ => by simp [Rel.mine, h]).symm
  | .sub q, h => by
    simp only [Rel.eval]
    rw [← q.same_result (db := db) hs (by simpa [Rel.g7] using h)]
    exact (List.filter_eq_self.2 fun w _ => decide_eq_true (by trivial)).symm
theorem Joins.same_run {ls db sel o K own e0 fs S} (h0 : ∀ y ∈ own, e0 y = none) (hown : ∀ f ∈ fs, f.1 ∈ own)
    (safe : ∀ J e, Stage o own e0 fs J e → Good o S J e → Safe o K e) (safe0 : Safe o K e0) :
    ∀ (js : Joins) (J : List Nat) (envs envs' : List Env), js.g7 ls K = true → js.aliases.Nodup →
      (∀ x ∈ js.aliases, x ∉ J ∧ x ∈ own) → (∀ y ∈ J, y ∈ own) → Ahead fs js →
      (∀ x ∈ js.listed ls, x ∈ K) → (∀ x ∈ K, x ∈ js.aliases → x ∈ js.listed ls) →
      (∀ e ∈ envs, Stage o own e0 fs J e) → Agree (Good o S J) envs envs' →
      Agree (Good o S (js.aliases.reverse ++ J)) (js.run db sel o e0 envs) (js.run (only ls o db) sel o e0 envs')
  | .nil, J, envs, envs', _, _, _, _, _, _, _, _, hG => by simpa [Joins.run, Joins.aliases] using hG
  | .cons m k x r on js, J, envs, envs', hg, hn, hj, hJ, ha, hl, hk, hs, hG => by
    have hf := Ahead.from (o := o) (db := db) (sel := sel) ha hn
    simp only [Joins.g7, Bool.and_eq_true] at hg
    simp only [Joins.aliases, List.nodup_cons] at hn
    have hx := hj x (by simp [Joins.aliases])
    have mine : ∀ e w, Safe o K (bind e x w) → r.mine ls o w := by
      intro e w h
      cases r with
      | sub q => trivial
      | table t =>
        intro ht
        have := h x (hl x (by simp [Joins.listed, ht])) (by simp [bind_same])
        rwa [org_same] at this
    have mine' : ∀ e w, Safe o K e → r.mine ls o w → Safe o K (bind e x w) := by
      intro e w h hw y hy hne
      by_cases hyx : y = x
      · subst hyx
        have := hk y hy (by simp [Joins.aliases])
        cases r with
        | sub q => simp only [Joins.listed] at this; exact absurd (js.listed_own _ this) hn.1
        | table t =>
          simp only [Joins.listed] at this
          split at this
          · rename_i ht; rw [org_same]; exact hw ht
          · exact absurd (js.listed_own _ this) hn.1
      · rw [bind_ne _ _ hyx] at hne; rw [org_ne _ _ hyx]; exact h y hy hne
    have next : Agree (Good o S (x :: J))
        (if keep sel m then Whole.step k x e0 (fun e => r.eval db sel o e) (fun e => on.eval db sel o e) envs else envs)
        (if keep sel m then Whole.step k x e0 (fun e => r.eval (only ls o db) sel o e) (fun e => on.eval (only ls o db) sel o e) envs' else envs') := by
      split
      · refine step_agree (q := r.mine ls o) hx.1 hG (fun e he => (hs e he).later x hx.2 hx.1) (fun y hy => h0 y (hJ y hy)) ?_ ?_ ?_ ?_
        · rintro e (rfl | ⟨he, hgood⟩)
          · exact r.same_rows safe0 hg.1.1
          · exact r.same_rows (safe J e (hs e he) hgood) hg.1.1
        · intro e he hgood w hw
          exact on.same_result (mine' e w (safe J e (hs e he) hgood) hw) hg.1.2
        · intro e he hgood w hw hS
          exact mine e w (safe (x :: J) _ ((hs e he).pair hx.1 hx.2 hf.1 hw) ((Good.bind hx.1).2 ⟨hS, hgood⟩))
        · intro hkr w hgood
          exact mine e0 w (safe (x :: J) _ (Stage.alone h0 hx.2 hown hf.1 hkr) hgood)
      · exact hG.and fun e h y hy => h y (by simp [hy])
    have := Joins.same_run (ls := ls) (db := db) (sel := sel) h0 hown safe safe0 js (x :: J) _ _ hg.2 hn.2
      (fun y hy => ⟨by
        have := hj y (by simp [Joins.aliases, hy])
        simp only [List.mem_cons, not_or]
        exact ⟨by rintro rfl; exact hn.1 hy, this.1⟩, (hj y (by simp [Joins.aliases, hy])).2⟩)
      (fun y hy => by
        simp only [List.mem_cons] at hy
        rcases hy with rfl | hy
        · exact hx.2
        · exact hJ y hy) hf.2
      (fun y hy => hl y (by
        cases r with
        | sub q => simpa only [Joins.listed] using hy
        | table t => simp only [Joins.listed]; split <;> simp [hy]))
      (fun y hy hya => by
        have := hk y hy (by simp [Joins.aliases, hya])
        cases r with
        | sub q => simpa only [Joins.listed] using this
        | table t =>
          simp only [Joins.listed] at this
          split at this
          · simp only [List.mem_cons] at this
            rcases this with rfl | h
            · exact absurd hya hn.1
            · exact h
          · exact this)
      (by
        split
        · exact Stage.step h0 hx.1 hx.2 hown hf.1 hs
        · exact fun e he => (hs e he).skip) next
    simpa [Joins.run, Joins.aliases] using this
/-- G7: a query that the rule accepts gives the same result as if the listed
tables had no rows of others. -/
theorem Query.same_result {ls db on o outer e} (hs : Safe o outer e) : ∀ q : Query, q.g7 ls outer = true →
    q.eval db on o e = q.eval (only ls o db) on o e
  | .set op a b, h => by
    simp only [Query.g7, Bool.and_eq_true] at h
    simp only [Query.eval]; rw [a.same_result hs h.1, b.same_result hs h.2]
  | .select js wh cols post, h => by
    simp only [Query.g7, Bool.and_eq_true, decide_eq_true_eq, List.all_eq_true, List.contains_iff_mem] at h
    obtain ⟨⟨⟨⟨hn, hl⟩, hj⟩, hw⟩, hc⟩ := h
    have h0 : ∀ y ∈ js.aliases, enter js.aliases e y = none := fun y hy => by simp [enter, hy]
    have hout : ∀ y, y ∉ js.aliases → enter js.aliases e y = e y := fun y hy => by simp [enter, hy]
    let K := known ls outer js wh
    let S := Wanted K wh
    have safe : ∀ J e', Stage o js.aliases (enter js.aliases e) js.facts J e' → Good o S J e' → Safe o K e' := by
      intro J e' st hgood
      refine known_safe hs (fun y hy => (st.outer y hy).trans (hout y hy)) (fun f hf ho hsrc => ?_) st.facts
      by_cases hJ : f.1 ∈ J
      · exact .inr (.inl (hgood f.1 hJ ⟨f, hf, rfl, hsrc⟩))
      · exact .inl (st.later _ ho hJ)
    have st0 : Stage o js.aliases (enter js.aliases e) js.facts [] (enter js.aliases e) :=
      ⟨fun y hy _ => h0 y hy, fun _ _ => rfl, fun f hf => .inl (h0 _ (js.facts_own f hf))⟩
    have safe0 := safe [] _ st0 (fun y hy => by simp at hy)
    have fin : ∀ db', ∀ e' ∈ js.run db' on o (enter js.aliases e) [enter js.aliases e],
        wh.eval db' on o e' = .t → Safe o K e' ∧ Good o S js.aliases e' := by
      intro db' e' he' hwh
      have st := Joins.stage h0 js.facts_own js [] [enter js.aliases e] hn (fun x hx => ⟨by simp, hx⟩) (fun f hf _ => hf)
        (fun e he => by simp at he; subst he; exact st0) e' he'
      have hf := wh.facts_hold hwh
      have sf : Safe o K e' := known_safe hs (fun y hy => (st.outer y hy).trans (hout y hy))
        (fun f h _ _ => .inr (.inr (hf f h))) st.facts
      refine ⟨sf, fun y _ ⟨f, hm, hy, hsrc⟩ => ?_⟩
      have := hf f hm
      subst hy
      rcases hsrc with h2 | ⟨z, hz, h2⟩
      · simpa [Holds, h2] using this
      · simp only [Holds, h2] at this
        obtain ⟨v, h1, h3⟩ := this
        rw [h1, ← h3]
        exact sf z hz fun hn => by simp [orgOf_none hn] at h3
    have run := Joins.same_run (ls := ls) (db := db) (sel := on) (S := S) h0 js.facts_own safe safe0 js [] [enter js.aliases e] [enter js.aliases e] hj hn
      (fun x hx => ⟨by simp, hx⟩) (by simp) (fun f hf _ => hf) hl known_own
      (fun e he => by simp at he; subst he; exact st0) rfl
    have stage := Joins.stage (db := db) (sel := on) h0 js.facts_own js [] [enter js.aliases e] hn (fun x hx => ⟨by simp, hx⟩) (fun f hf _ => hf)
        (fun e he => by simp at he; subst he; exact st0)
    simp only [Query.eval]
    have kept := filter_agree (p := fun e => decide (wh.eval db on o e = .t))
      (p0 := fun e => decide (wh.eval (only ls o db) on o e = .t)) run
      (fun e he h y hy => (fin db e he (by simpa using h)).2 y (by simpa using hy))
      (fun e he h y hy => (fin _ e he (by simpa using h)).2 y (by simpa using hy))
      (fun e he hgood => by
        have := safe _ e (stage e he) hgood
        rw [wh.same_result this hw])
    rw [← kept]
    congr 1
    refine List.map_congr_left fun e' he' => ?_
    simp only [List.mem_filter, decide_eq_true_eq] at he'
    rw [cols.same_evals (fin db e' he'.1 he'.2).1 hc]
end

/-- Two databases that differ only in rows of others give the same result. -/
theorem Query.isolated {ls db db' on o e} (q : Query) (h : q.g7 ls [] = true)
    (hd : only ls o db = only ls o db') : q.eval db on o e = q.eval db' on o e := by
  have s : Safe o [] e := fun y hy => by simp at hy
  rw [q.same_result s h, hd, ← q.same_result s h]

/-! ## G3 to G5: forgetting a name

`v` says which names may be forgotten. The other names are selected or not, but
the same on both sides. -/

def still (v : Nat → Bool) : Mark → Bool
  | none => true
  | some i => !v i

mutual
/-- No name in `v` is used. -/
def Cond.fixed (v : Nat → Bool) : Cond → Bool
  | .org _ | .same _ _ | .base _ => true
  | .list _ l => l.fixed v
  | .any _ q => q.fixed v
  | .fn _ l qs => l.fixed v && qs.fixed v
def Conds.fixed (v : Nat → Bool) : Conds → Bool
  | .nil => true
  | .cons m c l => still v m && c.fixed v && l.fixed v
def Queries.fixed (v : Nat → Bool) : Queries → Bool
  | .nil => true
  | .cons q l => q.fixed v && l.fixed v
def Rel.fixed (v : Nat → Bool) : Rel → Bool
  | .table _ => true
  | .sub q => q.fixed v
def Joins.fixed (v : Nat → Bool) : Joins → Bool
  | .nil => true
  | .cons m _ _ r on js => still v m && r.fixed v && on.fixed v && js.fixed v
def Query.fixed (v : Nat → Bool) : Query → Bool
  | .select js wh cols _ => js.fixed v && wh.fixed v && cols.fixed v
  | .set _ a b => a.fixed v && b.fixed v
end

def Post.isEach : Post → Bool | .each _ _ => true | .all _ => false

mutual
/-- The rules G3 to G5 for the names in `v`: they mark conditions of an OR only,
and nothing on the way to the result turns fewer rows into more. -/
def Cond.g3 (v : Nat → Bool) : Cond → Bool
  | .org _ | .same _ _ | .base _ => true
  | .list op l => l.g3 v op
  | .any _ q => q.g3 v
  | .fn _ l qs => l.fixed v && qs.fixed v
def Conds.g3 (v : Nat → Bool) (op : Op) : Conds → Bool
  | .nil => true
  | .cons m c l => (decide (op = .or) || still v m) && c.g3 v && l.g3 v op
def Rel.g3 (v : Nat → Bool) : Rel → Bool
  | .table _ => true
  | .sub q => q.g3 v
/-- `before`: the relations so far do not use `v`. -/
def Joins.g3 (v : Nat → Bool) (before : Bool) : Joins → Bool
  | .nil => true
  | .cons m k _ r on js =>
    still v m && (match k with
      | .inner => r.g3 v && on.g3 v
      | .left => r.fixed v && on.fixed v
      | _ => before && r.fixed v && on.fixed v) &&
    js.g3 v (before && r.fixed v && on.fixed v)
def Query.g3 (v : Nat → Bool) : Query → Bool
  | .select js wh cols post =>
    js.fixed v && wh.fixed v && cols.fixed v || post.isEach && js.g3 v true && wh.g3 v && cols.fixed v
  | .set .except a b => a.g3 v && b.fixed v
  | .set _ a b => a.g3 v && b.g3 v
end

/-- `each` without LIMIT and the like. -/
def Post.free : Post → Post
  | .each f _ => .each f fun l => List.range l.length
  | p => p

mutual
/-- The query without LIMIT and the like where `v` is used. A shorter list can
move other rows into a LIMIT, but only rows that this query has too. -/
def Cond.free (v : Nat → Bool) : Cond → Cond
  | .list op l => .list op (l.free v)
  | .any p q => .any p (q.free v)
  | c => c
def Conds.free (v : Nat → Bool) : Conds → Conds
  | .nil => .nil
  | .cons m c l => .cons m (c.free v) (l.free v)
def Rel.free (v : Nat → Bool) : Rel → Rel
  | .table t => .table t
  | .sub q => .sub (q.free v)
def Joins.free (v : Nat → Bool) : Joins → Joins
  | .nil => .nil
  | .cons m k x r on js => .cons m k x (r.free v) (on.free v) (js.free v)
def Query.free (v : Nat → Bool) : Query → Query
  | .select js wh cols post =>
    if js.fixed v && wh.fixed v && cols.fixed v then .select js wh cols post
    else .select (js.free v) (wh.free v) cols post.free
  | .set op a b => .set op (a.free v) (b.free v)
end

theorem Joins.free_aliases {v} : ∀ js : Joins, (js.free v).aliases = js.aliases
  | .nil => rfl
  | .cons _ _ _ _ _ js => by simp [Joins.free, Joins.aliases, js.free_aliases]

mutual
theorem Cond.free_fixed {v} : ∀ c : Cond, c.fixed v = true → c.free v = c
  | .org _, _ | .same _ _, _ | .base _, _ | .fn _ _ _, _ => by simp [Cond.free]
  | .list op l, h => by simp only [Cond.free]; rw [l.free_fixed (by simpa [Cond.fixed] using h)]
  | .any p q, h => by simp only [Cond.free]; rw [q.free_fixed (by simpa [Cond.fixed] using h)]
theorem Conds.free_fixed {v} : ∀ l : Conds, l.fixed v = true → l.free v = l
  | .nil, _ => rfl
  | .cons m c l, h => by
    simp only [Conds.fixed, Bool.and_eq_true] at h
    simp only [Conds.free]; rw [c.free_fixed h.1.2, l.free_fixed h.2]
theorem Rel.free_fixed {v} : ∀ r : Rel, r.fixed v = true → r.free v = r
  | .table _, _ => rfl
  | .sub q, h => by simp only [Rel.free]; rw [q.free_fixed (by simpa [Rel.fixed] using h)]
theorem Query.free_fixed {v} : ∀ q : Query, q.fixed v = true → q.free v = q
  | .select js wh cols post, h => by
    simp only [Query.fixed] at h
    simp only [Query.free, h, ite_true]
  | .set op a b, h => by
    simp only [Query.fixed, Bool.and_eq_true] at h
    simp only [Query.free]; rw [a.free_fixed h.1, b.free_fixed h.2]
end

/-- `on` is `on'` without some names of `v`. -/
structure Fewer (v : Nat → Bool) (on on' : Sel) : Prop where
  sub : ∀ i, on i = true → on' i = true
  same : ∀ i, v i = false → on i = on' i

theorem Fewer.keep {v on on'} (hf : Fewer v on on') {m} (h : still v m = true) : keep on m = keep on' m := by
  cases m with
  | none => rfl
  | some i => exact hf.same i (by simpa [still] using h)

mutual
theorem Cond.eval_fixed {v db on on' o e} (hf : Fewer v on on') : ∀ c : Cond, c.fixed v = true →
    c.eval db on o e = c.eval db on' o e
  | .org _, _ | .same _ _, _ | .base _, _ => by simp [Cond.eval]
  | .list op l, h => by simp only [Cond.eval]; exact l.fold_fixed hf op (by simpa [Cond.fixed] using h)
  | .any p q, h => by simp only [Cond.eval]; rw [q.eval_fixed hf (by simpa [Cond.fixed] using h)]
  | .fn f l qs, h => by
    simp only [Cond.fixed, Bool.and_eq_true] at h
    simp only [Cond.eval]; rw [l.evals_fixed hf h.1, qs.evals_fixed hf h.2]
theorem Conds.fold_fixed {v db on on' o e} (hf : Fewer v on on') (op : Op) : ∀ l : Conds, l.fixed v = true →
    l.fold db on o e op = l.fold db on' o e op
  | .nil, _ => rfl
  | .cons m c l, h => by
    simp only [Conds.fixed, Bool.and_eq_true] at h
    simp only [Conds.fold]; rw [c.eval_fixed hf h.1.2, l.fold_fixed hf op h.2, hf.keep h.1.1]
theorem Conds.evals_fixed {v db on on' o e} (hf : Fewer v on on') : ∀ l : Conds, l.fixed v = true →
    l.evals db on o e = l.evals db on' o e
  | .nil, _ => rfl
  | .cons m c l, h => by
    simp only [Conds.fixed, Bool.and_eq_true] at h
    simp only [Conds.evals]; rw [c.eval_fixed hf h.1.2, l.evals_fixed hf h.2]
theorem Queries.evals_fixed {v db on on' o e} (hf : Fewer v on on') : ∀ l : Queries, l.fixed v = true →
    l.evals db on o e = l.evals db on' o e
  | .nil, _ => rfl
  | .cons q l, h => by
    simp only [Queries.fixed, Bool.and_eq_true] at h
    simp only [Queries.evals]; rw [q.eval_fixed hf h.1, l.evals_fixed hf h.2]
theorem Rel.eval_fixed {v db on on' o e} (hf : Fewer v on on') : ∀ r : Rel, r.fixed v = true →
    r.eval db on o e = r.eval db on' o e
  | .table _, _ => by simp [Rel.eval]
  | .sub q, h => by simp only [Rel.eval]; exact q.eval_fixed hf (by simpa [Rel.fixed] using h)
theorem Joins.run_fixed {v db on on' o e0} (hf : Fewer v on on') : ∀ (js : Joins) envs, js.fixed v = true →
    js.run db on o e0 envs = js.run db on' o e0 envs
  | .nil, _, _ => by simp [Joins.run]
  | .cons m k x r c js, envs, h => by
    simp only [Joins.fixed, Bool.and_eq_true] at h
    have h1 : (fun e => r.eval db on o e) = fun e => r.eval db on' o e := funext fun e => r.eval_fixed hf h.1.1.2
    have h2 : (fun e => c.eval db on o e) = fun e => c.eval db on' o e := funext fun e => c.eval_fixed hf h.1.2
    simp only [Joins.run]; rw [h1, h2, hf.keep h.1.1.1, js.run_fixed hf _ h.2]
theorem Query.eval_fixed {v db on on' o e} (hf : Fewer v on on') : ∀ q : Query, q.fixed v = true →
    q.eval db on o e = q.eval db on' o e
  | .select js wh cols post, h => by
    simp only [Query.fixed, Bool.and_eq_true] at h
    have h1 : (fun e => wh.eval db on o e) = fun e => wh.eval db on' o e := funext fun e => wh.eval_fixed hf h.1.2
    have h1 := fun e => congrFun h1 e
    have h2 : (fun e => (e, cols.evals db on o e)) = fun e => (e, cols.evals db on' o e) :=
      funext fun e => by rw [cols.evals_fixed hf h.2]
    simp only [Query.eval]; rw [js.run_fixed hf _ h.1.1, h2]; simp only [h1]
  | .set op a b, h => by
    simp only [Query.fixed, Bool.and_eq_true] at h
    simp only [Query.eval]; rw [a.eval_fixed hf h.1, b.eval_fixed hf h.2]
end

/-- More rows make EXISTS and IN no less true. -/
theorem any_mono {p : Row → V} {l l' : List Row} (h : ∀ r ∈ l, r ∈ l') :
    V.le ((l.map p).foldr V.or .f) ((l'.map p).foldr V.or .f) := by
  have bound : ∀ (l : List Row) (b : V), (∀ r ∈ l, V.le (p r) b) → V.le ((l.map p).foldr V.or .f) b := by
    intro l b h
    induction l with
    | nil => cases b <;> simp [V.le]
    | cons r l ih =>
      have h1 := h r (by simp)
      have h2 := ih fun r hr => h r (by simp [hr])
      simp only [List.map_cons, List.foldr_cons]
      revert h1 h2
      generalize (l.map p).foldr V.or .f = z
      generalize p r = y
      cases y <;> cases z <;> cases b <;> simp [V.le, V.or]
  have elem : ∀ (l : List Row), ∀ r ∈ l, V.le (p r) ((l.map p).foldr V.or .f) := by
    intro l r hr
    induction l with
    | nil => simp at hr
    | cons a l ih =>
      simp only [List.map_cons, List.foldr_cons]
      simp only [List.mem_cons] at hr
      rcases hr with rfl | hr
      · generalize (l.map p).foldr V.or .f = z
        cases p r <;> cases z <;> simp [V.le, V.or]
      · exact le_or_right (ih hr)
  exact bound l _ fun r hr => elem l' r (h r hr)

theorem step_inner {x e0 rows rows' ok ok' envs envs'} (h : ∀ e ∈ envs, e ∈ envs')
    (hr : ∀ e, ∀ r ∈ rows e, r ∈ rows' e) (hok : ∀ e, V.le (ok e) (ok' e)) :
    ∀ e ∈ step .inner x e0 rows ok envs, e ∈ step .inner x e0 rows' ok' envs' := by
  intro e he
  simp only [step, keepsLeft, keepsRight, List.mem_append, List.mem_flatMap] at he ⊢
  simp at he ⊢
  obtain ⟨a, ha, r, ⟨h1, h2⟩, rfl⟩ := he
  exact ⟨a, h a ha, r, ⟨hr a r h1, le_t (h2 ▸ hok _)⟩, rfl⟩

theorem step_left {x e0 rows ok envs envs'} (h : ∀ e ∈ envs, e ∈ envs') :
    ∀ e ∈ step .left x e0 rows ok envs, e ∈ step .left x e0 rows ok envs' := by
  intro e he
  simp only [step, List.mem_append, List.mem_flatMap] at he ⊢
  rcases he with ⟨a, ha, he⟩ | he
  · exact .inl ⟨a, h a ha, he⟩
  · simp [keepsRight] at he

theorem mem_each {f} {pick} {l : List (Env × List (List Row))} {e w} (h : w ∈ runPost e l (.each f pick)) :
    ∃ p ∈ l, f p.1 p.2 = w := by
  simp only [runPost, List.mem_filterMap] at h
  obtain ⟨i, _, h⟩ := h
  have := List.mem_of_getElem? h
  simpa using this

theorem each_free {f} {l : List (Env × List (List Row))} {e p} (h : p ∈ l) :
    f p.1 p.2 ∈ runPost e l (.each f fun l => List.range l.length) := by
  simp only [runPost, List.mem_filterMap, List.mem_range]
  obtain ⟨i, hi, rfl⟩ := List.getElem_of_mem h
  exact ⟨i, by simpa using hi, by simp [List.getElem?_eq_getElem hi]⟩

mutual
theorem Cond.forget {v db on on' o e} (hf : Fewer v on on') : ∀ c : Cond, c.g3 v = true →
    V.le (c.eval db on o e) ((c.free v).eval db on' o e)
  | .org _, _ | .same _ _, _ | .base _, _ => by simp [Cond.eval, Cond.free, le_refl]
  | .list op l, h => by simp only [Cond.eval, Cond.free]; exact l.forget hf op (by simpa [Cond.g3] using h)
  | .any p q, h => by
    simp only [Cond.eval, Cond.free]; exact any_mono (q.forget hf (by simpa [Cond.g3] using h))
  | .fn f l qs, h => by
    have : Cond.fixed v (.fn f l qs) = true := by simpa [Cond.g3, Cond.fixed] using h
    simp only [Cond.free]; rw [Cond.eval_fixed hf _ this]; exact le_refl _
theorem Conds.forget {v db on on' o e} (hf : Fewer v on on') (op : Op) : ∀ l : Conds, l.g3 v op = true →
    V.le (l.fold db on o e op) ((l.free v).fold db on' o e op)
  | .nil, _ => le_refl _
  | .cons m c l, h => by
    simp only [Conds.g3, Bool.and_eq_true, Bool.or_eq_true, decide_eq_true_eq] at h
    have h1 := c.forget (db := db) (o := o) (e := e) hf h.1.2
    have h2 := l.forget (db := db) (o := o) (e := e) hf op h.2
    simp only [Conds.fold, Conds.free]
    cases hk : Spec.keep on m
    · cases hk' : Spec.keep on' m
      · simpa using h2
      · rcases h.1.1 with rfl | hs
        · simpa [Op.app] using le_or_right h2
        · rw [hf.keep hs, hk'] at hk; simp at hk
    · have hk' : Spec.keep on' m = true := by
        cases m with
        | none => rfl
        | some i => exact hf.sub i hk
      simp only [hk', ite_true]
      cases op
      · exact and_mono h1 h2
      · exact or_mono h1 h2
theorem Rel.forget {v db on on' o e} (hf : Fewer v on on') : ∀ r : Rel, r.g3 v = true →
    ∀ w ∈ r.eval db on o e, w ∈ (r.free v).eval db on' o e
  | .table _, _ => by simp [Rel.eval, Rel.free]
  | .sub q, h => by simp only [Rel.eval, Rel.free]; exact q.forget hf (by simpa [Rel.g3] using h)
theorem Joins.forget {v db on on' o e0} (hf : Fewer v on on') : ∀ (js : Joins) before envs envs',
    js.g3 v before = true → (∀ e ∈ envs, e ∈ envs') → (before = true → envs = envs') →
    ∀ e ∈ js.run db on o e0 envs, e ∈ (js.free v).run db on' o e0 envs'
  | .nil, _, _, _, _, hs, _ => by simpa [Joins.run, Joins.free] using hs
  | .cons m k x r c js, before, envs, envs', h, hs, he => by
    simp only [Joins.g3, Bool.and_eq_true] at h
    simp only [Joins.run, Joins.free]
    have hk := hf.keep h.1.1
    have fixed : r.fixed v = true → c.fixed v = true →
        (fun e => r.eval db on o e) = (fun e => (r.free v).eval db on' o e) ∧
        (fun e => c.eval db on o e) = (fun e => (c.free v).eval db on' o e) := fun h1 h2 =>
      ⟨funext fun e => by rw [r.free_fixed h1, r.eval_fixed hf h1], funext fun e => by rw [c.free_fixed h2, c.eval_fixed hf h2]⟩
    refine js.forget hf _ _ _ h.2 ?_ ?_
    · rw [hk]
      split
      · cases k with
        | inner =>
          have h1 := h.1.2; simp only [Bool.and_eq_true] at h1
          exact step_inner hs (fun e => r.forget hf h1.1) (fun e => c.forget hf h1.2)
        | left =>
          have h1 := h.1.2; simp only [Bool.and_eq_true] at h1
          rw [(fixed h1.1 h1.2).1, (fixed h1.1 h1.2).2]
          exact step_left hs
        | right =>
          have h1 := h.1.2; simp only [Bool.and_eq_true] at h1
          rw [(fixed h1.1.2 h1.2).1, (fixed h1.1.2 h1.2).2, he h1.1.1]; exact fun _ h => h
        | full =>
          have h1 := h.1.2; simp only [Bool.and_eq_true] at h1
          rw [(fixed h1.1.2 h1.2).1, (fixed h1.1.2 h1.2).2, he h1.1.1]; exact fun _ h => h
      · exact hs
    · intro hb
      simp only [Bool.and_eq_true] at hb
      rw [(fixed hb.1.2 hb.2).1, (fixed hb.1.2 hb.2).2, he hb.1.1, hk]
/-- P3 for a whole query: every row of the result with fewer names is a row of
the result with all of them, LIMIT and the like aside. -/
theorem Query.forget {v db on on' o e} (hf : Fewer v on on') : ∀ q : Query, q.g3 v = true →
    ∀ w ∈ q.eval db on o e, w ∈ (q.free v).eval db on' o e
  | .select js wh cols post, h => by
    by_cases hfix : (js.fixed v && wh.fixed v && cols.fixed v) = true
    · have : (Query.select js wh cols post).fixed v = true := by simpa only [Query.fixed] using hfix
      rw [Query.free_fixed _ this, Query.eval_fixed hf _ this]; exact fun _ h => h
    · simp only [Query.g3, hfix, Bool.false_or, Bool.and_eq_true] at h
      intro w hw
      cases post with
      | all f => simp [Post.isEach] at h
      | each f pick =>
        simp only [Query.eval] at hw
        obtain ⟨p, hp, rfl⟩ := mem_each hw
        simp only [Query.free]; rw [ite_eq_right hfix]
        simp only [Query.eval, Post.free, Joins.free_aliases]
        refine each_free (e := e) ?_
        simp only [List.mem_map, List.mem_filter, decide_eq_true_eq] at hp ⊢
        obtain ⟨a, ⟨h1, h2⟩, rfl⟩ := hp
        refine ⟨a, ⟨js.forget hf true _ _ h.1.1.2 (fun _ h => h) (fun _ => rfl) a h1, ?_⟩, ?_⟩
        · exact le_t (h2 ▸ wh.forget hf h.1.2)
        · rw [cols.evals_fixed hf h.2]
  | .set op a b, h => by
    intro w hw
    simp only [Query.eval, Query.free] at hw ⊢
    cases op <;> simp only [Query.g3, Bool.and_eq_true] at h <;> simp only [runSet] at hw ⊢ <;> simp at hw ⊢
    · exact hw.imp (a.forget hf h.1 w) (b.forget hf h.2 w)
    · exact ⟨a.forget hf h.1 w hw.1, b.forget hf h.2 w hw.2⟩
    · rw [b.free_fixed h.2, ← b.eval_fixed hf h.2]
      exact ⟨a.forget hf h.1 w hw.1, hw.2⟩
end

/-- At the top, aggregates and subqueries in the select list may use the names
too. Then this is about the rows that go into them. -/
theorem forget_kept {v db on on' o e0} (hf : Fewer v on on') {js : Joins} {wh : Cond}
    (h1 : js.g3 v true = true) (h2 : wh.g3 v = true) :
    ∀ e ∈ js.run db on o e0 [e0], wh.eval db on o e = .t →
      e ∈ (js.free v).run db on' o e0 [e0] ∧ (wh.free v).eval db on' o e = .t := fun e he hw =>
  ⟨js.forget hf true _ _ h1 (fun _ h => h) (fun _ => rfl) e he, le_t (hw ▸ wh.forget hf h2)⟩

/-- The rule for the query itself. What `forget_kept` says is true for every
SELECT of a UNION. -/
def Query.top (v : Nat → Bool) : Query → Bool
  | .select js wh _ _ => js.g3 v true && wh.g3 v
  | .set .union a b => a.top v && b.top v
  | q => q.g3 v

/-- Forgetting the single name `n`. -/
theorem fewer_without (on : Sel) (n : Nat) : Fewer (· == n) (without on n) on :=
  ⟨fun i h => by simp [without] at h; exact h.1, fun i h => by simp at h; simp [without, h]⟩

end Whole
