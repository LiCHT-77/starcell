-------------------------------- MODULE Starcell --------------------------------
(***************************************************************************)
(* internal/env.Manager の並行実行モデル。                                 *)
(*                                                                         *)
(* 1 ステップ = Go 側の 1 つの原子的な区間（m.mu を取る区間、または 1 つの  *)
(* ファイルシステム操作）。スレッドは HTTP ハンドラ 1 本に対応する。        *)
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
  usedEnv,    \* 一度使った id は再利用しない（id はランダム）
  usedSnap,
  pc,         \* スレッドの位置
  tEnv,       \* スレッドが掴んでいる環境 id
  tSnap,      \* スレッドが掴んでいるスナップショット id
  tLower,     \* Clone が snapshot.json から読んだ Lower
  torn        \* 書き込みの最中に取られたスナップショット

vars == <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower, mounted,
          open, usedEnv, usedSnap, pc, tEnv, tSnap, tLower, torn>>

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
(* Overlay.Materialize は upper/work/merged を MkdirAll してから mount する *)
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

Idle(t) ==
  /\ pc'    = [pc    EXCEPT ![t] = "idle"]
  /\ tEnv'  = [tEnv  EXCEPT ![t] = NoEnv]
  /\ tSnap' = [tSnap EXCEPT ![t] = NoSnap]
  /\ tLower' = [tLower EXCEPT ![t] = {}]

(***************************************************************************)
(* Manager.Create                                                          *)
(***************************************************************************)
CreateStart(t) ==
  /\ pc[t] = "idle"
  /\ \E e \in EnvIDs \ usedEnv :
       /\ usedEnv'  = usedEnv \cup {e}
       /\ envMeta'  = envMeta \cup {e}
       /\ envLower' = [envLower EXCEPT ![e] = {}]
       /\ tEnv'     = [tEnv EXCEPT ![t] = e]
  /\ pc' = [pc EXCEPT ![t] = "create_use"]
  /\ UNCHANGED <<envDir, snapMeta, snapDiff, snapLower, mounted, open,
                 usedSnap, tSnap, tLower, torn>>

CreateUse(t) ==
  /\ pc[t] = "create_use"
  /\ Use(tEnv[t])
  /\ pc' = [pc EXCEPT ![t] = "create_done"]
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, usedEnv,
                 usedSnap, tEnv, tSnap, tLower, torn>>

CreateDone(t) ==
  /\ pc[t] = "create_done"
  /\ Done(tEnv[t])
  /\ Idle(t)
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, usedEnv,
                 usedSnap, torn>>

(***************************************************************************)
(* Exec / ReadFile / WriteFile / ListDir: Get -> use -> 本体 -> release     *)
(***************************************************************************)
OpGet(t) ==
  /\ pc[t] = "idle"
  /\ \E e \in envMeta :
       /\ tEnv' = [tEnv EXCEPT ![t] = e]
  /\ pc' = [pc EXCEPT ![t] = "op_use"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, usedEnv, usedSnap, tSnap, tLower, torn>>

OpUse(t) ==
  /\ pc[t] = "op_use"
  /\ IF Mountable(tEnv[t])
       THEN /\ Use(tEnv[t])
            /\ pc' = [pc EXCEPT ![t] = "op_run"]
            /\ UNCHANGED <<tEnv, tSnap, tLower>>
       ELSE /\ Idle(t)                      \* Materialize が失敗して error
            /\ UNCHANGED <<envDir, mounted, open>>
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, usedEnv,
                 usedSnap, torn>>

OpRun(t) ==
  /\ pc[t] = "op_run"
  /\ pc' = [pc EXCEPT ![t] = "op_done"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, usedEnv, usedSnap, tEnv, tSnap, tLower, torn>>

OpDone(t) ==
  /\ pc[t] = "op_done"
  /\ Done(tEnv[t])
  /\ Idle(t)
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, usedEnv,
                 usedSnap, torn>>

(***************************************************************************)
(* Manager.Destroy: Get したあと m.mu の下で open を消し、Release して      *)
(* RemoveAll する。参照カウントは見ない。                                  *)
(***************************************************************************)
DestroyGet(t) ==
  /\ pc[t] = "idle"
  /\ \E e \in envMeta : tEnv' = [tEnv EXCEPT ![t] = e]
  /\ pc' = [pc EXCEPT ![t] = "destroy_run"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, usedEnv, usedSnap, tSnap, tLower, torn>>

DestroyRun(t) ==
  /\ pc[t] = "destroy_run"
  /\ LET e == tEnv[t] IN
       /\ open'    = [open    EXCEPT ![e] = 0]      \* delete(m.open, id)
       /\ mounted' = [mounted EXCEPT ![e] = FALSE]  \* fs.Release
       /\ envDir'  = [envDir  EXCEPT ![e] = FALSE]  \* os.RemoveAll
       /\ envMeta' = envMeta \ {e}
  /\ Idle(t)
  /\ UNCHANGED <<envLower, snapMeta, snapDiff, snapLower, usedEnv, usedSnap,
                 torn>>

(***************************************************************************)
(* Manager.Capture: use -> diff を作る -> snapshot.json -> release          *)
(***************************************************************************)
CaptureGet(t) ==
  /\ pc[t] = "idle"
  /\ \E e \in envMeta : tEnv' = [tEnv EXCEPT ![t] = e]
  /\ pc' = [pc EXCEPT ![t] = "capture_use"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, usedEnv, usedSnap, tSnap, tLower, torn>>

CaptureUse(t) ==
  /\ pc[t] = "capture_use"
  /\ IF Mountable(tEnv[t])
       THEN /\ Use(tEnv[t])
            /\ pc' = [pc EXCEPT ![t] = "capture_copy"]
            /\ UNCHANGED <<tEnv, tSnap, tLower>>
       ELSE /\ Idle(t)
            /\ UNCHANGED <<envDir, mounted, open>>
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, usedEnv,
                 usedSnap, torn>>

CaptureCopy(t) ==
  /\ pc[t] = "capture_copy"
  /\ LET e == tEnv[t] IN
     IF envDir[e]
       THEN \E s \in SnapIDs \ usedSnap :
              /\ usedSnap'  = usedSnap \cup {s}
              /\ snapDiff'  = snapDiff \cup {s}
              /\ snapLower' = [snapLower EXCEPT ![s] = envLower[e]]
              /\ torn'      = [torn EXCEPT ![s] =
                                 \E u \in Threads \ {t} :
                                   pc[u] = "op_run" /\ tEnv[u] = e]
              /\ tSnap'     = [tSnap EXCEPT ![t] = s]
              /\ pc'        = [pc EXCEPT ![t] = "capture_meta"]
              /\ UNCHANGED tEnv
       ELSE /\ pc' = [pc EXCEPT ![t] = "capture_done"]   \* CopyTree が失敗
            /\ UNCHANGED <<snapDiff, snapLower, usedSnap, tEnv, tSnap, torn>>
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, mounted, open, usedEnv,
                 tLower>>

CaptureMeta(t) ==
  /\ pc[t] = "capture_meta"
  /\ snapMeta' = snapMeta \cup {tSnap[t]}
  /\ pc' = [pc EXCEPT ![t] = "capture_done"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapDiff, snapLower, mounted,
                 open, usedEnv, usedSnap, tEnv, tSnap, tLower, torn>>

CaptureDone(t) ==
  /\ pc[t] = "capture_done"
  /\ Done(tEnv[t])
  /\ Idle(t)
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, usedEnv,
                 usedSnap, torn>>

(***************************************************************************)
(* Manager.Clone: snapshot.json を読む -> env.json を書く -> use/release    *)
(***************************************************************************)
CloneRead(t) ==
  /\ pc[t] = "idle"
  /\ \E s \in snapMeta :
       /\ tSnap'  = [tSnap EXCEPT ![t] = s]
       /\ tLower' = [tLower EXCEPT ![t] = snapLower[s] \cup {s}]
  /\ pc' = [pc EXCEPT ![t] = "clone_create"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, usedEnv, usedSnap, tEnv, torn>>

CloneCreate(t) ==
  /\ pc[t] = "clone_create"
  /\ \E e \in EnvIDs \ usedEnv :
       /\ usedEnv'  = usedEnv \cup {e}
       /\ envMeta'  = envMeta \cup {e}
       /\ envLower' = [envLower EXCEPT ![e] = tLower[t]]
       /\ tEnv'     = [tEnv EXCEPT ![t] = e]
  /\ pc' = [pc EXCEPT ![t] = "clone_use"]
  /\ UNCHANGED <<envDir, snapMeta, snapDiff, snapLower, mounted, open,
                 usedSnap, tSnap, tLower, torn>>

CloneUse(t) ==
  /\ pc[t] = "clone_use"
  /\ IF Mountable(tEnv[t])
       THEN /\ Use(tEnv[t])
            /\ pc' = [pc EXCEPT ![t] = "clone_done"]
            /\ UNCHANGED <<tEnv, tSnap, tLower>>
       ELSE /\ Idle(t)          \* create は env.json を残したまま RemoveAll する
            /\ UNCHANGED <<envDir, mounted, open>>
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, usedEnv,
                 usedSnap, torn>>

CloneDone(t) ==
  /\ pc[t] = "clone_done"
  /\ Done(tEnv[t])
  /\ Idle(t)
  /\ UNCHANGED <<envMeta, envLower, snapMeta, snapDiff, snapLower, usedEnv,
                 usedSnap, torn>>

(***************************************************************************)
(* Manager.DeleteSnapshot: snapshot.json を読む -> List() で参照を探す ->   *)
(* RemoveAll。環境の Lower だけを見る。                                    *)
(***************************************************************************)
DeleteSnapRead(t) ==
  /\ pc[t] = "idle"
  /\ \E s \in snapMeta : tSnap' = [tSnap EXCEPT ![t] = s]
  /\ pc' = [pc EXCEPT ![t] = "delsnap_list"]
  /\ UNCHANGED <<envMeta, envDir, envLower, snapMeta, snapDiff, snapLower,
                 mounted, open, usedEnv, usedSnap, tEnv, tLower, torn>>

DeleteSnapList(t) ==
  /\ pc[t] = "delsnap_list"
  /\ IF \E e \in envMeta : tSnap[t] \in envLower[e]
       THEN /\ Idle(t)                              \* ErrInUse
            /\ UNCHANGED <<snapMeta, snapDiff>>
       ELSE /\ pc' = [pc EXCEPT ![t] = "delsnap_remove"]
            /\ UNCHANGED <<snapMeta, snapDiff, tEnv, tSnap, tLower>>
  /\ UNCHANGED <<envMeta, envDir, envLower, snapLower, mounted, open, usedEnv,
                 usedSnap, torn>>

DeleteSnapRemove(t) ==
  /\ pc[t] = "delsnap_remove"
  /\ snapMeta' = snapMeta \ {tSnap[t]}
  /\ snapDiff' = snapDiff \ {tSnap[t]}
  /\ Idle(t)
  /\ UNCHANGED <<envMeta, envDir, envLower, snapLower, mounted, open, usedEnv,
                 usedSnap, torn>>

Step(t) ==
  \/ CreateStart(t) \/ CreateUse(t) \/ CreateDone(t)
  \/ OpGet(t) \/ OpUse(t) \/ OpRun(t) \/ OpDone(t)
  \/ DestroyGet(t) \/ DestroyRun(t)
  \/ CaptureGet(t) \/ CaptureUse(t) \/ CaptureCopy(t) \/ CaptureMeta(t)
  \/ CaptureDone(t)
  \/ CloneRead(t) \/ CloneCreate(t) \/ CloneUse(t) \/ CloneDone(t)
  \/ DeleteSnapRead(t) \/ DeleteSnapList(t) \/ DeleteSnapRemove(t)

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
