-------------------------------- MODULE Starcell --------------------------------
(***************************************************************************)
(* internal/env.Manager の並行実行モデル。                                 *)
(*                                                                         *)
(* 1 ステップ = Go 側の 1 つの原子的な区間（ロックを取る区間、または 1 つの *)
(* ファイルシステム操作）。スレッドは HTTP ハンドラ 1 本に対応する。        *)
(*                                                                         *)
(* 環境ごとのガード（shared / exclusive）と m.refs は Manager と同じ順序で  *)
(* 取る。デッドロックの検査は入れていない（ガード -> refs の一方向のみ）。  *)
(***************************************************************************)
EXTENDS Integers, FiniteSets

CONSTANTS EnvIDs, SnapIDs, Threads

VARIABLES
  envMeta,    \* environments/<id>/env.json がある
  envDir,     \* environments/<id>/ がある
  envLower,   \* env.json の Lower が指すスナップショット
  snapMeta,   \* snapshots/<id>/snapshot.json がある
  snapDiff,   \* snapshots/<id>/diff がある
  snapLower,  \* snapshot.json の Lower が指すスナップショット
  mounted,    \* merged に overlay が載っている
  open,       \* Manager.open の参照カウント（キー無しは 0）
  gShared,    \* 環境ごとのガードを共有で持っているスレッド数
  gExcl,      \* 環境ごとのガードを排他で持っている
  refsHeld,   \* m.refs を持っている
  known,      \* 生成要求が返った環境 id。クライアントが名指しできる
  knownSnap,
  usedEnv,    \* 一度使った id は再利用しない（id はランダム）
  usedSnap,
  pc,         \* スレッドの位置
  tEnv,       \* スレッドが掴んでいる環境 id
  tSnap,      \* スレッドが掴んでいるスナップショット id
  tLower,     \* Clone が snapshot.json から読んだ Lower
  torn        \* 書き込みの最中に取られたスナップショット

vars == <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower, mounted,
          open, gShared, gExcl, refsHeld, known, knownSnap, usedEnv, usedSnap,
          pc, tEnv, tSnap, tLower, torn>>

\* idle のスレッドが掴んでいる値は読まれない。状態数を抑えるため固定する。
NoEnv  == CHOOSE e \in EnvIDs : TRUE
NoSnap == CHOOSE s \in SnapIDs : TRUE

Init ==
  /\ envMeta  = {}
  /\ envDir   = [e \in EnvIDs |-> FALSE]
  /\ envLower = [e \in EnvIDs |-> {}]
  /\ snapMeta = {}
  /\ snapDiff = {}
  /\ snapLower = [s \in SnapIDs |-> {}]
  /\ mounted  = [e \in EnvIDs |-> FALSE]
  /\ open     = [e \in EnvIDs |-> 0]
  /\ gShared  = [e \in EnvIDs |-> 0]
  /\ gExcl    = [e \in EnvIDs |-> FALSE]
  /\ refsHeld = FALSE
  /\ known    = {}
  /\ knownSnap = {}
  /\ usedEnv  = {}
  /\ usedSnap = {}
  /\ pc       = [t \in Threads |-> "idle"]
  /\ tEnv     = [t \in Threads |-> NoEnv]
  /\ tSnap    = [t \in Threads |-> NoSnap]
  /\ tLower   = [t \in Threads |-> {}]
  /\ torn     = [s \in SnapIDs |-> FALSE]

(***************************************************************************)
(* Manager.use / Manager.done。use は m.mu の下で Materialize して          *)
(* open[e]++、done は open[e]-- して 0 以下なら Release する。              *)
(* Overlay.Materialize は upper/work/merged を MkdirAll してから mount する  *)
(* ので、env.json が消えていてもディレクトリは生える。                     *)
(***************************************************************************)
Mountable(e) == envLower[e] \subseteq snapDiff

Use(e) ==
  /\ envDir'  = [envDir  EXCEPT ![e] = TRUE]
  /\ mounted' = [mounted EXCEPT ![e] = TRUE]
  /\ open'    = [open    EXCEPT ![e] = @ + 1]

Done(e) ==
  /\ open' = [open EXCEPT ![e] = @ - 1]
  /\ mounted' = IF open[e] - 1 > 0 THEN mounted ELSE [mounted EXCEPT ![e] = FALSE]
  /\ UNCHANGED envDir

(***************************************************************************)
(* 環境ごとのガード。読みとコマンドは同時に走り、Destroy と Capture は      *)
(* それらが終わるのを待つ。実装の Destroy は待つ前に実行中のコマンドを      *)
(* 中断するが、ここでは OpRun はいつ終わってもよいので、その区別は         *)
(* 不変条件には現れない。                                                  *)
(***************************************************************************)
TakeShared(e) ==
  /\ ~gExcl[e]
  /\ gShared' = [gShared EXCEPT ![e] = @ + 1]
  /\ UNCHANGED gExcl

DropShared(e) ==
  /\ gShared' = [gShared EXCEPT ![e] = @ - 1]
  /\ UNCHANGED gExcl

TakeExcl(e) ==
  /\ ~gExcl[e]
  /\ gShared[e] = 0
  /\ gExcl' = [gExcl EXCEPT ![e] = TRUE]
  /\ UNCHANGED gShared

DropExcl(e) ==
  /\ gExcl' = [gExcl EXCEPT ![e] = FALSE]
  /\ UNCHANGED gShared

Idle(t) ==
  /\ pc'     = [pc     EXCEPT ![t] = "idle"]
  /\ tEnv'   = [tEnv   EXCEPT ![t] = NoEnv]
  /\ tSnap'  = [tSnap  EXCEPT ![t] = NoSnap]
  /\ tLower' = [tLower EXCEPT ![t] = {}]

(***************************************************************************)
(* Manager.Create                                                          *)
(***************************************************************************)
CreateWrite(t) ==
  /\ pc[t] = "idle"
  /\ \E e \in EnvIDs \ usedEnv :
       /\ usedEnv'  = usedEnv \cup {e}
       /\ envMeta'  = envMeta \cup {e}
       /\ envLower' = [envLower EXCEPT ![e] = {}]
       /\ tEnv'     = [tEnv EXCEPT ![t] = e]
  /\ pc' = [pc EXCEPT ![t] = "create_use"]
  /\ UNCHANGED <<envDir, snapMeta, snapDiff, snapLower, mounted, open, gShared,
                 gExcl, refsHeld, known, knownSnap, usedSnap, tSnap, tLower,
                 torn>>

CreateUse(t) ==
  /\ pc[t] = "create_use"
  /\ Use(tEnv[t])
  /\ pc' = [pc EXCEPT ![t] = "create_done"]
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, gShared,
                 gExcl, refsHeld, known, knownSnap, usedEnv, usedSnap, tEnv,
                 tSnap, tLower, torn>>

CreateDone(t) ==
  /\ pc[t] = "create_done"
  /\ Done(tEnv[t])
  /\ known' = known \cup {tEnv[t]}
  /\ Idle(t)
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, gShared,
                 gExcl, refsHeld, knownSnap, usedEnv, usedSnap, torn>>

(***************************************************************************)
(* Exec / ReadFile / WriteFile / ListDir:                                  *)
(* shared guard -> Get -> use -> 本体 -> release -> guard を返す            *)
(***************************************************************************)
OpTake(t) ==
  /\ pc[t] = "idle"
  /\ \E e \in known :
       /\ TakeShared(e)
       /\ tEnv' = [tEnv EXCEPT ![t] = e]
  /\ pc' = [pc EXCEPT ![t] = "op_get"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, refsHeld, known, knownSnap, usedEnv, usedSnap,
                 tSnap, tLower, torn>>

OpGet(t) ==
  /\ pc[t] = "op_get"
  /\ IF tEnv[t] \in envMeta
       THEN /\ pc' = [pc EXCEPT ![t] = "op_use"]
            /\ UNCHANGED <<gShared, gExcl, tEnv, tSnap, tLower>>
       ELSE /\ DropShared(tEnv[t])          \* ErrNotFound
            /\ Idle(t)
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, refsHeld, known, knownSnap, usedEnv, usedSnap,
                 torn>>

OpUse(t) ==
  /\ pc[t] = "op_use"
  /\ IF Mountable(tEnv[t])
       THEN /\ Use(tEnv[t])
            /\ pc' = [pc EXCEPT ![t] = "op_run"]
            /\ UNCHANGED <<gShared, gExcl, tEnv, tSnap, tLower>>
       ELSE /\ DropShared(tEnv[t])          \* Materialize が失敗して error
            /\ Idle(t)
            /\ UNCHANGED <<envDir, mounted, open>>
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, refsHeld,
                 known, knownSnap, usedEnv, usedSnap, torn>>

OpRun(t) ==
  /\ pc[t] = "op_run"
  /\ pc' = [pc EXCEPT ![t] = "op_done"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, gShared, gExcl, refsHeld, known, knownSnap,
                 usedEnv, usedSnap, tEnv, tSnap, tLower, torn>>

OpDone(t) ==
  /\ pc[t] = "op_done"
  /\ Done(tEnv[t])
  /\ DropShared(tEnv[t])
  /\ Idle(t)
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, refsHeld,
                 known, knownSnap, usedEnv, usedSnap, torn>>

(***************************************************************************)
(* Manager.Destroy: exclusive guard -> Get -> Release -> RemoveAll          *)
(***************************************************************************)
DestroyTake(t) ==
  /\ pc[t] = "idle"
  /\ \E e \in known :
       /\ TakeExcl(e)
       /\ tEnv' = [tEnv EXCEPT ![t] = e]
  /\ pc' = [pc EXCEPT ![t] = "destroy_get"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, refsHeld, known, knownSnap, usedEnv, usedSnap,
                 tSnap, tLower, torn>>

DestroyGet(t) ==
  /\ pc[t] = "destroy_get"
  /\ IF tEnv[t] \in envMeta
       THEN /\ pc' = [pc EXCEPT ![t] = "destroy_run"]
            /\ UNCHANGED <<gShared, gExcl, tEnv, tSnap, tLower>>
       ELSE /\ DropExcl(tEnv[t])
            /\ Idle(t)
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, refsHeld, known, knownSnap, usedEnv, usedSnap,
                 torn>>

DestroyRun(t) ==
  /\ pc[t] = "destroy_run"
  /\ LET e == tEnv[t] IN
       /\ mounted' = [mounted EXCEPT ![e] = FALSE]  \* fs.Release
       /\ envDir'  = [envDir  EXCEPT ![e] = FALSE]  \* os.RemoveAll
       /\ envMeta' = envMeta \ {e}
       /\ DropExcl(e)
  /\ Idle(t)
  /\ UNCHANGED <<envLower, snapMeta, snapDiff, snapLower, open, refsHeld,
                 known, knownSnap, usedEnv, usedSnap, torn>>

(***************************************************************************)
(* Manager.Capture: exclusive guard -> use -> m.refs -> diff ->            *)
(* snapshot.json -> release                                                *)
(***************************************************************************)
CaptureTake(t) ==
  /\ pc[t] = "idle"
  /\ \E e \in known :
       /\ TakeExcl(e)
       /\ tEnv' = [tEnv EXCEPT ![t] = e]
  /\ pc' = [pc EXCEPT ![t] = "capture_get"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, refsHeld, known, knownSnap, usedEnv, usedSnap,
                 tSnap, tLower, torn>>

CaptureGet(t) ==
  /\ pc[t] = "capture_get"
  /\ IF tEnv[t] \in envMeta
       THEN /\ pc' = [pc EXCEPT ![t] = "capture_use"]
            /\ UNCHANGED <<gShared, gExcl, tEnv, tSnap, tLower>>
       ELSE /\ DropExcl(tEnv[t])
            /\ Idle(t)
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, refsHeld, known, knownSnap, usedEnv, usedSnap,
                 torn>>

CaptureUse(t) ==
  /\ pc[t] = "capture_use"
  /\ IF Mountable(tEnv[t])
       THEN /\ Use(tEnv[t])
            /\ pc' = [pc EXCEPT ![t] = "capture_refs"]
            /\ UNCHANGED <<gShared, gExcl, tEnv, tSnap, tLower>>
       ELSE /\ DropExcl(tEnv[t])
            /\ Idle(t)
            /\ UNCHANGED <<envDir, mounted, open>>
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, refsHeld,
                 known, knownSnap, usedEnv, usedSnap, torn>>

CaptureRefs(t) ==
  /\ pc[t] = "capture_refs"
  /\ ~refsHeld
  /\ refsHeld' = TRUE
  /\ pc' = [pc EXCEPT ![t] = "capture_copy"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, gShared, gExcl, known, knownSnap, usedEnv,
                 usedSnap, tEnv, tSnap, tLower, torn>>

CaptureCopy(t) ==
  /\ pc[t] = "capture_copy"
  /\ LET e == tEnv[t] IN
     \E s \in SnapIDs \ usedSnap :
       /\ usedSnap'  = usedSnap \cup {s}
       /\ snapDiff'  = snapDiff \cup {s}
       /\ snapLower' = [snapLower EXCEPT ![s] = envLower[e]]
       /\ torn'      = [torn EXCEPT ![s] =
                          \E u \in Threads \ {t} :
                            pc[u] = "op_run" /\ tEnv[u] = e]
       /\ tSnap'     = [tSnap EXCEPT ![t] = s]
  /\ pc' = [pc EXCEPT ![t] = "capture_meta"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, mounted, open, gShared,
                 gExcl, refsHeld, known, knownSnap, usedEnv, tEnv, tLower>>

CaptureMeta(t) ==
  /\ pc[t] = "capture_meta"
  /\ snapMeta' = snapMeta \cup {tSnap[t]}
  /\ pc' = [pc EXCEPT ![t] = "capture_done"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapDiff, snapLower, mounted, open,
                 gShared, gExcl, refsHeld, known, knownSnap, usedEnv, usedSnap,
                 tEnv, tSnap, tLower, torn>>

CaptureDone(t) ==
  /\ pc[t] = "capture_done"
  /\ Done(tEnv[t])
  /\ DropExcl(tEnv[t])
  /\ refsHeld' = FALSE
  /\ knownSnap' = knownSnap \cup {tSnap[t]}
  /\ Idle(t)
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, known,
                 usedEnv, usedSnap, torn>>

(***************************************************************************)
(* Manager.Clone: m.refs -> snapshot.json を読む -> env.json を書く ->      *)
(* refs を返す -> use/release                                              *)
(***************************************************************************)
CloneRefs(t) ==
  /\ pc[t] = "idle"
  /\ ~refsHeld
  /\ refsHeld' = TRUE
  /\ pc' = [pc EXCEPT ![t] = "clone_read"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, gShared, gExcl, known, knownSnap, usedEnv,
                 usedSnap, tEnv, tSnap, tLower, torn>>

CloneRead(t) ==
  /\ pc[t] = "clone_read"
  /\ IF \E s \in knownSnap : s \in snapMeta
       THEN \E s \in knownSnap \cap snapMeta :
              /\ tSnap'  = [tSnap EXCEPT ![t] = s]
              /\ tLower' = [tLower EXCEPT ![t] = snapLower[s] \cup {s}]
              /\ pc'     = [pc EXCEPT ![t] = "clone_create"]
              /\ UNCHANGED <<refsHeld, tEnv>>
       ELSE /\ refsHeld' = FALSE            \* ErrNotFound
            /\ Idle(t)
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, gShared, gExcl, known, knownSnap, usedEnv,
                 usedSnap, torn>>

CloneCreate(t) ==
  /\ pc[t] = "clone_create"
  /\ \E e \in EnvIDs \ usedEnv :
       /\ usedEnv'  = usedEnv \cup {e}
       /\ envMeta'  = envMeta \cup {e}
       /\ envLower' = [envLower EXCEPT ![e] = tLower[t]]
       /\ tEnv'     = [tEnv EXCEPT ![t] = e]
  /\ refsHeld' = FALSE
  /\ pc' = [pc EXCEPT ![t] = "clone_use"]
  /\ UNCHANGED <<envDir, snapMeta, snapDiff, snapLower, mounted, open, gShared,
                 gExcl, known, knownSnap, usedSnap, tSnap, tLower, torn>>

CloneUse(t) ==
  /\ pc[t] = "clone_use"
  /\ IF Mountable(tEnv[t])
       THEN /\ Use(tEnv[t])
            /\ pc' = [pc EXCEPT ![t] = "clone_done"]
            /\ UNCHANGED <<envMeta, tEnv, tSnap, tLower>>
       ELSE /\ envMeta' = envMeta \ {tEnv[t]}   \* warm が RemoveAll する
            /\ envDir'  = [envDir EXCEPT ![tEnv[t]] = FALSE]
            /\ Idle(t)
            /\ UNCHANGED <<mounted, open>>
  /\ UNCHANGED <<envLower, snapMeta, snapDiff, snapLower, gShared, gExcl,
                 refsHeld, known, knownSnap, usedEnv, usedSnap, torn>>

CloneDone(t) ==
  /\ pc[t] = "clone_done"
  /\ Done(tEnv[t])
  /\ known' = known \cup {tEnv[t]}
  /\ Idle(t)
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, gShared,
                 gExcl, refsHeld, knownSnap, usedEnv, usedSnap, torn>>

(***************************************************************************)
(* Manager.DeleteSnapshot: m.refs -> snapshot.json を読む -> 環境と          *)
(* スナップショットの Lower を見る -> RemoveAll                            *)
(***************************************************************************)
DeleteSnapRefs(t) ==
  /\ pc[t] = "idle"
  /\ ~refsHeld
  /\ refsHeld' = TRUE
  /\ pc' = [pc EXCEPT ![t] = "delsnap_read"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, gShared, gExcl, known, knownSnap, usedEnv,
                 usedSnap, tEnv, tSnap, tLower, torn>>

DeleteSnapRead(t) ==
  /\ pc[t] = "delsnap_read"
  /\ IF \E s \in knownSnap : s \in snapMeta
       THEN \E s \in knownSnap \cap snapMeta :
              /\ tSnap' = [tSnap EXCEPT ![t] = s]
              /\ pc'    = [pc EXCEPT ![t] = "delsnap_list"]
              /\ UNCHANGED <<refsHeld, tEnv, tLower>>
       ELSE /\ refsHeld' = FALSE            \* ErrNotFound
            /\ Idle(t)
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, gShared, gExcl, known, knownSnap, usedEnv,
                 usedSnap, torn>>

DeleteSnapList(t) ==
  /\ pc[t] = "delsnap_list"
  /\ IF \/ \E e \in envMeta : tSnap[t] \in envLower[e]
        \/ \E s \in snapMeta : tSnap[t] \in snapLower[s]
       THEN /\ refsHeld' = FALSE            \* ErrInUse
            /\ Idle(t)
       ELSE /\ pc' = [pc EXCEPT ![t] = "delsnap_remove"]
            /\ UNCHANGED <<refsHeld, tEnv, tSnap, tLower>>
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, gShared, gExcl, known, knownSnap, usedEnv,
                 usedSnap, torn>>

DeleteSnapRemove(t) ==
  /\ pc[t] = "delsnap_remove"
  /\ snapMeta' = snapMeta \ {tSnap[t]}
  /\ snapDiff' = snapDiff \ {tSnap[t]}
  /\ refsHeld' = FALSE
  /\ Idle(t)
  /\ UNCHANGED <<envMeta, envDir, envLower, snapLower, mounted, open, gShared,
                 gExcl, known, knownSnap, usedEnv, usedSnap, torn>>

Step(t) ==
  \/ CreateWrite(t) \/ CreateUse(t) \/ CreateDone(t)
  \/ OpTake(t) \/ OpGet(t) \/ OpUse(t) \/ OpRun(t) \/ OpDone(t)
  \/ DestroyTake(t) \/ DestroyGet(t) \/ DestroyRun(t)
  \/ CaptureTake(t) \/ CaptureGet(t) \/ CaptureUse(t) \/ CaptureRefs(t)
  \/ CaptureCopy(t) \/ CaptureMeta(t) \/ CaptureDone(t)
  \/ CloneRefs(t) \/ CloneRead(t) \/ CloneCreate(t) \/ CloneUse(t)
  \/ CloneDone(t)
  \/ DeleteSnapRefs(t) \/ DeleteSnapRead(t) \/ DeleteSnapList(t)
  \/ DeleteSnapRemove(t)

Next == \E t \in Threads : Step(t)

Spec == Init /\ [][Next]_vars

(***************************************************************************)
(* 不変条件                                                                *)
(***************************************************************************)
Quiescent == \A t \in Threads : pc[t] = "idle"

\* 参照カウントが負にならない。負は Release の二重呼び出しを意味する。
RefcountNonNegative == \A e \in EnvIDs : open[e] >= 0

\* 本体を実行している間、その環境の root は mount されていて消えていない。
RootAliveWhileRunning ==
  \A t \in Threads :
    pc[t] \in {"op_run", "capture_copy"} =>
      /\ mounted[tEnv[t]]
      /\ envDir[tEnv[t]]

\* env.json が指す lower は全部ディスク上にある。
LowerLayersExist == \A e \in envMeta : envLower[e] \subseteq snapDiff

\* snapshot.json が指す lower も全部ディスク上にある（Clone の前提）。
SnapshotLowerExist == \A s \in snapMeta : snapLower[s] \subseteq snapDiff

\* 誰も動いていないとき、mount と参照カウントは残らない。
NoLeakWhenIdle ==
  Quiescent => \A e \in EnvIDs : open[e] = 0 /\ ~mounted[e]

\* 誰も動いていないとき、env.json の無いディレクトリは残らない。
NoOrphanDirWhenIdle ==
  Quiescent => \A e \in EnvIDs : envDir[e] => e \in envMeta

\* 書き込みの最中にスナップショットを取らない。
NoTornSnapshot == \A s \in SnapIDs : ~torn[s]

=============================================================================
