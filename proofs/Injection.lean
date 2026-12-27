import Spec
/-! Property P11: whatever values and choices an application passes, the SQL text
comes from the query file alone. No Mathlib, no `sorry`.

Unlike in Spec.lean, a template consists of the real strings, and `Query.sql`
gives the exact text that Go sends, with the values next to it. `make model`
compares both with Go. The calls are those that the methods of the generated
code make (internal/gen/injection_test.go), in any order and number.

`Val` is any type of values, so nothing can depend on what a value contains. -/
namespace Injection

/-! ## Templates, as in internal/rt/rt.go -/

mutual
inductive Node
  | text (s : String)
  | param (p : Nat)
  | opt (frag : Nat) (body : List Node)
  | list (pre sep empty : String) (needed : Bool) (entries : List Entry)
inductive Entry
  | item (frag : Nat) (body : List Node)     -- frag 0: always there
  | sort (frag : Nat) (fixed : Bool) (suffix : String) (body : List Node)
end

structure Query where
  placeholder : String        -- "$" or "?"
  parents : List Nat          -- for every name, the one that it needs, or 0
  filters : List (List Nat)
  body : List Node

structure Pick where
  frag : Nat
  desc : Bool

/-- A piece of the text: SQL from the template, or the place of value `p`. -/
inductive Piece
  | lit (s : String)
  | hole (p : Nat)
  | nothing                   -- UPDATE without any SET item: an error

/-- An entry of a list whose own nodes are rendered already. -/
structure Part where
  frag : Nat
  key : Option (Bool × String)
  out : List Piece

def direction (desc : Bool) : String := if desc then " DESC" else " ASC"

def keyOut (parts : List Part) (p : Pick) : List Piece :=
  parts.flatMap fun k => match k.key with
    | some (fixed, suffix) =>
      if k.frag = p.frag then k.out ++ (if fixed then [] else [.lit (direction p.desc)]) ++ [.lit suffix] else []
    | none => []

/-- The chosen keys go where the first `@sort` key is written. -/
def arrange (on : Nat → Bool) (keys : List (List Piece)) : List Part → List (List Piece)
  | [] => []
  | ⟨_, some _, _⟩ :: l => keys ++ arrange on [] l
  | ⟨f, none, out⟩ :: l => if f = 0 || on f then out :: arrange on keys l else arrange on keys l

def join (pre sep empty : String) (needed : Bool) : List (List Piece) → List Piece
  | [] => (if needed then [.nothing] else []) ++ [.lit empty]
  | x :: l => .lit pre :: x ++ l.flatMap (.lit sep :: ·)

mutual
def node (on : Nat → Bool) (picks : List Pick) : Node → List Piece
  | .text s => [.lit s]
  | .param p => [.hole p]
  | .opt f b => if on f then nodes on picks b else []
  | .list pre sep empty needed l =>
    let parts := entries on picks l
    join pre sep empty needed (arrange on (picks.map (keyOut parts)) parts)
def nodes (on : Nat → Bool) (picks : List Pick) : List Node → List Piece
  | [] => []
  | n :: l => node on picks n ++ nodes on picks l
def entry (on : Nat → Bool) (picks : List Pick) : Entry → Part
  | .item f b => ⟨f, none, nodes on picks b⟩
  | .sort f fixed suffix b => ⟨f, some (fixed, suffix), nodes on picks b⟩
def entries (on : Nat → Bool) (picks : List Pick) : List Entry → List Part
  | [] => []
  | e :: l => entry on picks e :: entries on picks l
end

def holes : List Piece → List Nat
  | [] => []
  | .hole p :: l => p :: holes l
  | _ :: l => holes l

/-- What is sent: SQL, or the placeholder that stands for value `p` and has the
number `n + 1`. -/
inductive Tok
  | lit (s : String)
  | mark (p n : Nat)

def toks : List Piece → List Nat → List Tok
  | .lit s :: l, ns => .lit s :: toks l ns
  | .hole p :: l, n :: ns => .mark p n :: toks l ns
  | _ :: l, ns => toks l ns
  | [], _ => []

def Tok.str (placeholder : String) : Tok → String
  | .lit s => s
  | .mark _ n => placeholder ++ toString (n + 1)

/-- Go: strings.Trim(text, " \n"). -/
def trim (s : String) : String :=
  let blank := fun c => c = ' ' || c = '\n'
  String.ofList ((s.toList.dropWhile blank).reverse.dropWhile blank).reverse

def write (placeholder : String) (ts : List Tok) : String :=
  trim (String.join (ts.map (Tok.str placeholder)))

def Query.pieces (q : Query) (on : Nat → Bool) (picks : List Pick) : List Piece := nodes on picks q.body
def Query.toks (q : Query) (on : Nat → Bool) (picks : List Pick) : List Tok :=
  Injection.toks (q.pieces on picks) (Spec.numbers [] (holes (q.pieces on picks))).2
def Query.text (q : Query) (on : Nat → Bool) (picks : List Pick) : String :=
  write q.placeholder (q.toks on picks)
/-- Which value belongs to which placeholder. -/
def Query.params (q : Query) (on : Nat → Bool) (picks : List Pick) : List Nat :=
  (Spec.numbers [] (holes (q.pieces on picks))).1

/-! ## What Go code can do with a query -/

/-- The calls that generated methods make. `Input` is what the application passes. -/
inductive Call (Input : Type)
  | set (p : Nat) (v : Input)
  | select (frag : Nat)
  | order (frag : Nat) (desc : Bool) (own : Bool)  -- `own`: the key belongs to this query
  | everything

variable {Input Val : Type}

def selected : List (Call Input) → List Nat
  | [] => []
  | .select f :: l => f :: selected l
  | _ :: l => selected l
def picks : List (Call Input) → List Pick
  | [] => []
  | .order f d _ :: l => ⟨f, d⟩ :: picks l
  | _ :: l => picks l
def foreign : List (Call Input) → Bool
  | [] => false
  | .order _ _ own :: l => !own || foreign l
  | _ :: l => foreign l
def all : List (Call Input) → Bool
  | [] => false
  | .everything :: _ => true
  | _ :: l => all l
/-- `send p v` is what the driver gets for `v`; `none` if Go refuses it, such as a
range that ends before it starts. -/
def refused (send : Nat → Input → Option Val) : List (Call Input) → Bool
  | [] => false
  | .set p v :: l => (send p v).isNone || refused send l
  | _ :: l => refused send l
/-- The value of `p`: the last one that was set. -/
def value (send : Nat → Input → Option Val) (p : Nat) : List (Call Input) → Option Val
  | [] => none
  | .set p' v :: l => (value send p l).or (if p' = p then send p' v else none)
  | _ :: l => value send p l

def isOn (cs : List (Call Input)) (f : Nat) : Bool := (selected cs).contains f

def Query.needs (q : Query) (on : Nat → Bool) (f : Nat) : Bool :=
  let up := q.parents.getD f 0
  up = 0 || on up

/-- Whether Go sends anything, apart from values that it refuses. -/
def Query.allowed (q : Query) (cs : List (Call Input)) : Bool :=
  let on := isOn cs
  decide (selected cs).Nodup && (selected cs).all (fun f => f < q.parents.length && q.needs on f) &&
  !foreign cs &&
  decide ((picks cs).map Pick.frag).Nodup && (picks cs).all (fun p => p.frag < q.parents.length && q.needs on p.frag) &&
  !(q.pieces on (picks cs)).any (fun | .nothing => true | _ => false) &&
  q.filters.all (fun l => all cs || l.any on)

/-- The statement that is sent after these calls and its values, or `none` for an error. -/
def Query.sql (q : Query) (send : Nat → Input → Option Val) (cs : List (Call Input)) :
    Option (String × List (Option Val)) :=
  if !refused send cs && q.allowed cs then
    some (q.text (isOn cs) (picks cs), (q.params (isOn cs) (picks cs)).map (value send · cs))
  else none

/-! ## The text does not depend on the values -/

/-- A call without its value. -/
def Call.shape : Call Input → Call Unit
  | .set p _ => .set p ()
  | .select f => .select f
  | .order f d o => .order f d o
  | .everything => .everything

theorem selected_shape (cs : List (Call Input)) : selected (cs.map Call.shape) = selected cs := by
  induction cs with
  | nil => rfl
  | cons c l ih => cases c <;> simp [Call.shape, selected, ih]
theorem picks_shape (cs : List (Call Input)) : picks (cs.map Call.shape) = picks cs := by
  induction cs with
  | nil => rfl
  | cons c l ih => cases c <;> simp [Call.shape, picks, ih]

theorem sql_some {q : Query} {send : Nat → Input → Option Val} {cs s} (h : q.sql send cs = some s) :
    q.allowed cs = true ∧ s.1 = q.text (isOn cs) (picks cs) ∧
    s.2 = (q.params (isOn cs) (picks cs)).map (value send · cs) := by
  unfold Query.sql at h
  split at h
  · rename_i k
    simp only [Bool.and_eq_true] at k
    cases h
    exact ⟨k.2, rfl, rfl⟩
  · cases h

/-- P11. Two runs of the same code with different values, even of different
types, send the same text. A value can only lead to an error, and then nothing
is sent. -/
theorem same_text {Input' Val' : Type} (q : Query)
    {send : Nat → Input → Option Val} {send' : Nat → Input' → Option Val'}
    {cs : List (Call Input)} {cs' : List (Call Input')} {s s'}
    (same : cs.map Call.shape = cs'.map Call.shape)
    (h : q.sql send cs = some s) (h' : q.sql send' cs' = some s') : s.1 = s'.1 := by
  have a : selected cs = selected cs' := by rw [← selected_shape cs, same, selected_shape]
  have b : picks cs = picks cs' := by rw [← picks_shape cs, same, picks_shape]
  have c : isOn cs = isOn cs' := by funext f; simp [isOn, a]
  rw [(sql_some h).2.1, (sql_some h').2.1, b, c]

/-! ## All texts are known in advance -/

def tuples {α : Type} (xs : List α) : Nat → List (List α)
  | 0 => [[]]
  | n+1 => (tuples xs n).flatMap fun l => xs.map (· :: l)

theorem mem_tuples {α : Type} {xs : List α} : ∀ {l : List α}, (∀ x ∈ l, x ∈ xs) → l ∈ tuples xs l.length
  | [], _ => by simp [tuples]
  | a :: l, h => by
    simp only [List.length_cons, tuples, List.mem_flatMap, List.mem_map]
    exact ⟨l, mem_tuples (fun x hx => h x (by simp [hx])), a, h a (by simp), rfl⟩

/-- Every text of a query. It takes the query and nothing else. -/
def Query.texts (q : Query) : List String :=
  let n := q.parents.length
  let keys := (List.range n).flatMap fun f => [Pick.mk f false, Pick.mk f true]
  (tuples [false, true] n).flatMap fun on =>
    (List.range (n + 1)).flatMap fun k => (tuples keys k).map fun ps => q.text (on.getD · false) ps

theorem nodup_length {n : Nat} {l : List Nat} (nd : l.Nodup) (h : ∀ x ∈ l, x < n) : l.length ≤ n := by
  simpa using nd.length_le_of_subset (l₂ := List.range n) fun x hx => List.mem_range.mpr (h x hx)

/-- P11, for someone who also decides which methods are called, with which keys
and how often: what is sent is one of a finite number of texts that are known
when the code is generated. -/
theorem known_texts {q : Query} {send : Nat → Input → Option Val} {cs s}
    (h : q.sql send cs = some s) : s.1 ∈ q.texts := by
  obtain ⟨ok, e, _⟩ := sql_some h
  simp only [Query.allowed, Bool.and_eq_true, decide_eq_true_eq, List.all_eq_true] at ok
  obtain ⟨⟨⟨⟨⟨⟨_, sel⟩, _⟩, nd⟩, ps⟩, _⟩, _⟩ := ok
  simp only [Query.texts, List.mem_flatMap, List.mem_map, List.mem_range]
  refine ⟨(List.range q.parents.length).map (isOn cs), ?_, (picks cs).length, ?_, picks cs, ?_, ?_⟩
  · have := mem_tuples (xs := [false, true]) (l := (List.range q.parents.length).map (isOn cs))
      (fun x _ => by cases x <;> simp)
    simpa using this
  · have := nodup_length nd (n := q.parents.length) fun x hx => by
      obtain ⟨p, hp, rfl⟩ := List.mem_map.mp hx
      exact (ps p hp).1
    simp at this; omega
  · refine mem_tuples fun p hp => ?_
    simp only [List.mem_flatMap, List.mem_range]
    refine ⟨p.frag, (ps p hp).1, ?_⟩
    obtain ⟨f, d⟩ := p
    cases d <;> simp
  · rw [e]
    congr 1
    funext f
    by_cases hf : f < q.parents.length
    · simp [List.getD, hf]
    · have : isOn cs f = false := by
        cases k : isOn cs f with
        | false => rfl
        | true =>
          simp only [isOn, List.contains_iff_mem] at k
          exact absurd (sel f k).1 hf
      simp [List.getD, hf, this]

/-! ## What the text is made of, and where the values go -/

mutual
def Node.lits : Node → List String
  | .text s => [s]
  | .param _ => []
  | .opt _ b => litsL b
  | .list pre sep empty _ l => pre :: sep :: empty :: litsE l
def litsL : List Node → List String
  | [] => []
  | n :: l => n.lits ++ litsL l
def Entry.lits : Entry → List String
  | .item _ b => litsL b
  | .sort _ _ suffix b => suffix :: litsL b
def litsE : List Entry → List String
  | [] => []
  | e :: l => e.lits ++ litsE l
end

/-- The strings of the generated code from which all SQL is put together. -/
def Query.lits (q : Query) : List String := " ASC" :: " DESC" :: litsL q.body

/-- Every SQL string in the pieces is in `s`. -/
def From (s : List String) (ps : List Piece) : Prop := ∀ x, .lit x ∈ ps → x ∈ s

theorem From.app {s a b} (h : From s a) (k : From s b) : From s (a ++ b) :=
  fun x hx => (List.mem_append.mp hx).elim (h x) (k x)
theorem From.weaken {s t a} (h : From s a) (k : ∀ x ∈ s, x ∈ t) : From t a := fun x hx => k x (h x hx)

theorem from_arrange {s on} : ∀ {parts : List Part} {keys : List (List Piece)},
    (∀ p ∈ parts, From s p.out) → (∀ k ∈ keys, From s k) → ∀ o ∈ arrange on keys parts, From s o
  | [], _, _, _, o, ho => by simp [arrange] at ho
  | ⟨f, some k, out⟩ :: l, keys, hp, hk, o, ho => by
    simp only [arrange, List.mem_append] at ho
    exact ho.elim (hk o) (from_arrange (fun p h => hp p (by simp [h])) (by simp) o)
  | ⟨f, none, out⟩ :: l, keys, hp, hk, o, ho => by
    have ih := from_arrange (on := on) (fun p h => hp p (List.mem_cons_of_mem _ h)) hk
    simp only [arrange] at ho
    split at ho
    · cases ho with
      | head => exact hp ⟨f, none, out⟩ (by simp)
      | tail _ ho => exact ih o ho
    · exact ih o ho

theorem from_join {s pre sep empty needed l} (h1 : pre ∈ s) (h2 : sep ∈ s) (h3 : empty ∈ s)
    (h : ∀ o ∈ l, From s o) : From s (join pre sep empty needed l) := by
  intro x hx
  cases l with
  | nil => cases needed <;> simp [join] at hx <;> exact hx ▸ h3
  | cons o l =>
    simp only [join, List.cons_append, List.mem_cons, List.mem_append, List.mem_flatMap, Piece.lit.injEq] at hx
    rcases hx with rfl | hx | ⟨o', ho, rfl | hx⟩
    · exact h1
    · exact h o (by simp) x hx
    · exact h2
    · exact h o' (by simp [ho]) x hx

/-- What holds for the parts of a list: their own strings, and those of the keys. -/
def Good (s : List String) (p : Part) : Prop :=
  From s p.out ∧ ∀ k, p.key = some k → k.2 ∈ s

theorem from_key {s} (asc : " ASC" ∈ s) (desc : " DESC" ∈ s) {parts : List Part}
    (h : ∀ p ∈ parts, Good s p) (p : Pick) : From s (keyOut parts p) := by
  intro x hx
  simp only [keyOut, List.mem_flatMap] at hx
  obtain ⟨⟨f, key, out⟩, hk, hx⟩ := hx
  have g := h _ hk
  cases key with
  | none => simp at hx
  | some k =>
    obtain ⟨fixed, suffix⟩ := k
    simp only at hx
    split at hx
    · simp only [List.mem_append, List.mem_singleton, Piece.lit.injEq] at hx
      rcases hx with (hx | hx) | rfl
      · exact g.1 x hx
      · cases fixed <;> simp at hx
        subst hx; unfold direction; split
        · exact desc
        · exact asc
      · exact g.2 _ rfl
    · simp at hx

mutual
theorem from_node {s on picks} (asc : " ASC" ∈ s) (desc : " DESC" ∈ s) :
    ∀ n : Node, (∀ x ∈ n.lits, x ∈ s) → From s (node on picks n)
  | .text t, h => fun x hx => by simp [node] at hx; subst hx; exact h _ (by simp [Node.lits])
  | .param _, _ => fun x hx => by simp [node] at hx
  | .opt f b, h => by
    simp only [node]
    split
    · exact from_nodes asc desc b (by simpa [Node.lits] using h)
    · intro x hx; cases hx
  | .list pre sep empty needed l, h => by
    simp only [Node.lits, List.mem_cons] at h
    have g := from_entries (on := on) (picks := picks) asc desc l fun x hx => h x (by simp [hx])
    simp only [node]
    refine from_join (h _ (by simp)) (h _ (by simp)) (h _ (by simp)) (from_arrange (fun p hp => (g p hp).1) ?_)
    intro k hk
    obtain ⟨p, _, rfl⟩ := List.mem_map.mp hk
    exact from_key asc desc g p
theorem from_nodes {s on picks} (asc : " ASC" ∈ s) (desc : " DESC" ∈ s) :
    ∀ l : List Node, (∀ x ∈ litsL l, x ∈ s) → From s (nodes on picks l)
  | [], _ => fun x hx => by simp [nodes] at hx
  | n :: l, h => by
    simp only [litsL, List.mem_append] at h
    simp only [nodes]
    exact (from_node asc desc n fun x hx => h x (.inl hx)).app (from_nodes asc desc l fun x hx => h x (.inr hx))
theorem from_entry {s on picks} (asc : " ASC" ∈ s) (desc : " DESC" ∈ s) :
    ∀ e : Entry, (∀ x ∈ e.lits, x ∈ s) → Good s (entry on picks e)
  | .item f b, h => ⟨from_nodes asc desc b (by simpa [Entry.lits] using h), by simp [entry]⟩
  | .sort f fixed suffix b, h => by
    simp only [Entry.lits, List.mem_cons] at h
    exact ⟨from_nodes asc desc b fun x hx => h x (.inr hx), by simp [entry]; exact h _ (.inl rfl)⟩
theorem from_entries {s on picks} (asc : " ASC" ∈ s) (desc : " DESC" ∈ s) :
    ∀ l : List Entry, (∀ x ∈ litsE l, x ∈ s) → ∀ p ∈ entries on picks l, Good s p
  | [], _, _, hp => by simp [entries] at hp
  | e :: l, h, p, hp => by
    simp only [litsE, List.mem_append] at h
    simp only [entries, List.mem_cons] at hp
    rcases hp with rfl | hp
    · exact from_entry asc desc e fun x hx => h x (.inl hx)
    · exact from_entries asc desc l (fun x hx => h x (.inr hx)) p hp
end

theorem toks_lit {s} : ∀ {ps : List Piece} {ns}, .lit s ∈ toks ps ns → .lit s ∈ ps
  | [], _, h => by simp [toks] at h
  | .lit t :: l, ns, h => by
    simp only [toks, List.mem_cons, Tok.lit.injEq] at h
    rcases h with rfl | h
    · simp
    · exact .tail _ (toks_lit h)
  | .hole p :: l, [], h => .tail _ (toks_lit (by simpa [toks] using h))
  | .hole p :: l, n :: ns, h => .tail _ (toks_lit (by simpa [toks] using h))
  | .nothing :: l, ns, h => .tail _ (toks_lit (by simpa [toks] using h))

theorem toks_mark {α : Type} {f : Nat → Option α} {g : Nat → Option α} {p n} : ∀ {ps : List Piece} {ns : List Nat},
    ns.map f = (holes ps).map g → .mark p n ∈ toks ps ns → f n = g p
  | [], _, _, h => by simp [toks] at h
  | .lit t :: l, ns, e, h => toks_mark (ps := l) (by simpa [holes] using e) (by simpa [toks] using h)
  | .hole p' :: l, [], e, _ => by simp [holes] at e
  | .hole p' :: l, n' :: ns, e, h => by
    simp only [holes, List.map_cons, List.cons.injEq] at e
    simp only [toks, List.mem_cons, Tok.mark.injEq] at h
    rcases h with ⟨rfl, rfl⟩ | h
    · exact e.1
    · exact toks_mark e.2 h
  | .nothing :: l, ns, e, h => toks_mark (ps := l) (by simpa [holes] using e) (by simpa [toks] using h)

/-- No place for a value is lost: the placeholders are those of the pieces. -/
theorem toks_complete : ∀ {ps : List Piece} {ns : List Nat}, ns.length = (holes ps).length →
    (toks ps ns).filterMap (fun | .mark p _ => some p | .lit _ => none) = holes ps
  | [], ns, _ => by simp [toks, holes]
  | .lit _ :: l, ns, h => by simpa [toks, holes] using toks_complete (ps := l) (by simpa [holes] using h)
  | .nothing :: l, ns, h => by simpa [toks, holes] using toks_complete (ps := l) (by simpa [holes] using h)
  | .hole _ :: l, [], h => by simp [holes] at h
  | .hole _ :: l, _ :: ns, h => by simpa [toks, holes] using toks_complete (ps := l) (by simpa [holes] using h)

/-- P11, in detail: the text is a sequence of strings of the template and of
placeholders. There is one placeholder for each value written there, in the same
order, and the value sent under its number is the one the application gave. -/
theorem only_placeholders {q : Query} {send : Nat → Input → Option Val} {cs s}
    (h : q.sql send cs = some s) : ∃ ts : List Tok,
      s.1 = write q.placeholder ts ∧
      (∀ x, .lit x ∈ ts → x ∈ q.lits) ∧
      ts.filterMap (fun | .mark p _ => some p | .lit _ => none) = holes (q.pieces (isOn cs) (picks cs)) ∧
      ∀ p n, .mark p n ∈ ts → s.2[n]? = some (value send p cs) := by
  obtain ⟨_, e, a⟩ := sql_some h
  have ok := Spec.placeholders_ok (holes (q.pieces (isOn cs) (picks cs))) []
  refine ⟨q.toks (isOn cs) (picks cs), e, fun x hx => ?_, ?_, fun p n hm => ?_⟩
  · exact from_nodes (s := q.lits) (by simp [Query.lits]) (by simp [Query.lits]) q.body
      (fun y hy => by simp [Query.lits, hy]) x (toks_lit hx)
  · exact toks_complete (by simpa using congrArg List.length ok)
  · have := toks_mark (f := ((q.params (isOn cs) (picks cs))[·]?)) (g := some) ok hm
    rw [a, List.getElem?_map, this]; rfl

/-! ## What this excludes

`Injectable` says that a value has influence on the text. -/

def Injectable (build : String → Option (String × List (Option Val))) : Prop :=
  ∃ v v' s s', build v = some s ∧ build v' = some s' ∧ s.1 ≠ s'.1

/-- No method of any generated query is injectable, wherever the attacker's
value `v` is used. -/
theorem not_injectable (q : Query) (send : Nat → Input → Option Val) (code : String → List (Call Input))
    (fixed : ∀ v v', (code v).map Call.shape = (code v').map Call.shape) :
    ¬ Injectable fun v => q.sql send (code v) :=
  fun ⟨v, v', _, _, h, h', ne⟩ => ne (same_text q (fixed v v') h h')

/-- The definition does not hold for everything: with SQL put together from strings,
a value adds a condition of its own. -/
def byHand (title : String) : Option (String × List (Option String)) :=
  some ("SELECT * FROM documents WHERE org_id = 1 AND title = '" ++ title ++ "'", [])
example : Injectable byHand :=
  ⟨"plan", "' OR TRUE --", _, _, rfl, rfl, by decide⟩

/-- The same query and the same value here. -/
def titled : Query :=
  { placeholder := "$", parents := [0], filters := [], body :=
    [.text "SELECT * FROM documents WHERE org_id = 1 AND title = ", .param 0] }
example : titled.sql (fun _ v => some v) [.set 0 "' OR TRUE --"] =
    some ("SELECT * FROM documents WHERE org_id = 1 AND title = $1", [some "' OR TRUE --"]) := by decide

end Injection
