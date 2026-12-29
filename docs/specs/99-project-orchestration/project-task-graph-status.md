# Project Task Graph — gap analysis and checklist

Started 28 December 2026 on baseline `9843bb0c`. Plan: [project-task-graph-plan.md](project-task-graph-plan.md).

"Before" is the state of the baseline: **I** implemented, **P** partially implemented, **M** missing, **C** conflicting. "Now" is `done` only when the behavior is implemented, connected and tested.

| # | Decision | Phase | Before | What was missing or wrong | Now |
| --- | --- | --- | --- | --- | --- |
| 1 | Hybrid control | 1, 3 | P | Unknown chat text became an executable step | done: TestUnclearTextNeverBecomesAStep, TestAddParallelJoinsTheNextStepAndKeepsRunningWork, TestGraphEditsInChat |
| 2 | Adaptive authority | 1, 3 | P | No check of the actor on removal, interruption, scope or pins | done: TestLeadRefinesPendingWorkAlone, TestLeadAsksTheOwnerForMaterialChanges, TestAgentRetryDoesNotAnswerForTheOwner, TestWorkerHasNoOwnerRights |
| 3 | Independent branches | 2 | C | One failed step set the whole task to `needs_input`, which stopped dispatch | done: TestFailedBranchGoesOnFromItsCheckpoint, TestApprovalHoldsOnlyTheStepsBehindIt, TestLateAssignmentQuestionHoldsOnlyItsStep |
| 4 | Resume before retry | 2 | P | Interrupted and failed tries lost their files; no changed strategy | done: TestFailedBranchGoesOnFromItsCheckpoint, TestLostConnectionWaitsAndIsNotARepair, TestLostReviewIsTriedAgain, TestLeadChangesTheApproachOnce |
| 5 | One Pure Coordinator | 1, 2 | C | A failed step was handed to the lead as its worker | done: TestAnotherWorkerTakesOverAndNeverTheLead, TestLeadAsWorkerHasItsOwnSession |
| 6 | Communication through Lana | 1 | P | Workers could not report a bad input through the engine | done: TestWorkerHasNoOwnerRights, TestClaudeWorkerStartsNoOtherAgents, TestInvalidInputGoesToItsProducer. Other CLI tools get this rule in the prompt only |
| 7 | Shared context | 1, 4 | P | No contracts, no source revision | done: TestDraftWritesContractsAndInputs, TestOwnerEditsAContract, TestResearchScenario |
| 8 | Resumable workers | 2 | P | A new try never continued the earlier session or files | done: TestRepairContinuesTheClaudeConversation, TestResumeSurvivesAGitHiccup, TestFolderOfRepositoriesSurvivesAGitHiccup, TestStepsRunWithoutAUsableGit, TestLostConversationStartsAgain, TestChangedAssignmentStartsANewConversation. Claude Code continues its session; other tools get the handover |
| 9 | Adaptive review | 1 | P | Gates accepted stale or unrelated approvals; a worker's own step counted as review | done: TestAtMostTwoReviewRounds, TestStaleOrUnrelatedApprovalDoesNotPassAGate, TestPassedWorkIsNoReview, TestReviewHoldsOnlyForTheSameWork |
| 10 | Selective revision | 3 | P | Preview did not list what a change affects | done: TestPreviewIsBoundToTheExactChange, TestEditsAreValidatedAtPreviewAndApply, TestAnUncertainExternalStepCannotBeEdited, TestAddParallelJoinsTheNextStepAndKeepsRunningWork |
| 11 | Adaptive monitoring | 6 | P | No focus on active steps, no recovery reason | done: TestProgressShowsAndALoopStops, TestReadProgress, task-plan.test.tsx |
| 12 | Resource scheduling | 5 | P | Free RAM on macOS was a constant | done: TestTwelveJobsOnFourSlots, TestFreeRAMIsMeasured, TestCPUPressureHasTwoMarks, TestCPUMeterNeverBlocks, TestCPUIsMeasuredHere, TestStepsOnALinkedLaptopTakeNoSlotHere, TestSlotIsFreeOnlyAfterTheStop |
| 13 | Workspace isolation | 4 | P | Git worktrees only; the rest shares one folder | done: TestPlainFolderWritersWaitForEachOther, TestPlainResultUndoAndUse, TestDestinationConflict |
| 14 | Capability matching | 5 | P | Skills and tools of a stage were not checked | done: TestStageNeedsAreChecked, TestPinWaitsWhereAutoFallsBack |
| 15 | Hybrid storage | 4 | P | Outputs had no digest, location or real version | done: TestVideoRunsOnlyWhatAChangedSentenceAffects, TestRestoreMakesANewVersion, TestUndoNeverDeletesAnOwnerFile, TestUndoKeepsARecordedOwnerFile, TestDeliveryTakesTheNewestContent |
| 16 | Impact analysis | 4 | C | Every change reset all later steps | done: TestSameOutputKeepsTheConsumers, TestChangedOutputRunsTheConsumers, TestNewContractRechecksOnlyWhoUsesIt |
| 17 | Token efficiency | 1, 5 | P | No proof that routine work calls no model | done: TestRoutineWorkStartsNoAgent, TestLargeGraphRunsEveryStepOnce |
| 18 | Quota policy | 5 | C | A token ceiling per task | done: TestPaidCreditNeverTakesOverByItself, TestProjectTaskDoesNotFallBackToPaidCredit, TestProjectTaskNeverTakesAPaidAccountFromThePool, TestPlanTargetsLeaveOutPaidAccounts, TestProjectStepGetsNoAPIKeyOfItsTool, TestAgentsChooseNoPaidModel, TestAgentsChooseNoPaidAgent, TestDraftWithAPaidWorkerAsksTheOwner, TestNewStepInheritsNoPaidAgent, TestTokenLimitOfAProjectOnlyGoesDown, TestUsageOfAllTasksByAccount |
| 19 | Artifact handoff | 1 | M | | done: TestInvalidInputGoesToItsProducer, TestRepeatedInvalidInputAsksTheOwner, TestLostInputComesBack |
| 20 | Selective context | 1 | P | Input versions were not sent or stored | done: TestInputEdgeNamesTheOutput, TestSameOutputKeepsTheConsumers, TestResearchScenario |
| 21 | Contract-first planning | 3 | M | | done: TestCodingScenario, TestNewContractRechecksOnlyWhoUsesIt |
| 22 | Dependency types | 3 | P | The lead could not plan input edges | done: TestInputEdgeNamesTheOutput, TestDraftWritesContractsAndInputs |
| 23 | Contract creation | 3 | M | | done: TestDraftWritesContractsAndInputs, TestOwnerEditsAContract |
| 24 | Minimum necessary steps | 3 | P | Prompt only | done: TestPlanningFollowsTheChosenStrategy. How well the lead combines work depends on its model |
| 25 | Execution strategy | 3 | M | | done: TestPlanningFollowsTheChosenStrategy, TestSetStrategy, TestTaskWorkersLimit |
| 26 | Multiple groups, one Lead | 3 | M | | done: task-plan-model.test.ts, TestLargeGraphRunsEveryStepOnce, TestWorkerHasNoOwnerRights |
| 27 | Elastic workers | 3, 5 | P | No limit of workers for one task | done: TestTaskWorkersLimit, TestTwelveJobsOnFourSlots, TestLargeGraphRunsEveryStepOnce |
| 28 | Authority across groups | 3 | I | One engine, one lead | done: TestLeadAsksTheOwnerForMaterialChanges, TestSlotsAreFairBetweenProjectsAndTasks |
| 29 | Capability discovery | 5 | I | Live catalog, checked again before dispatch | done: TestStageNeedsAreChecked, TestPinWaitsWhereAutoFallsBack. Agents of a linked laptop are known only by its report |
| 30 | Stage-first assignment | 5 | M | A missing stage fell back to the lead in silence | done: TestEmptyDesignAndReviewStagesAskOnce, TestDraftedPlanAsksForTheReviewer, TestLeadPlansOnTheStagesOfTheBoard, TestDraftRespectsNeededStagesAndTheLead, TestUnusedStagesAndNamedAgentsAreNotAsked, TestAddedStepsAskForTheirAgent, TestLeadAsWorkerHasItsOwnSession |
| 31 | Assignment lifetime | 5 | P | No way to keep a choice for later tasks | done: TestEmptyDesignAndReviewStagesAskOnce, TestOwnerReassignsAndPins |
| 32 | Multiple instances | 5 | I | | done: TestOneProfileManySessions |
| 33 | Model and effort | 5 | P | Actual values were recorded; Auto is not explicit | done: TestPlanningFollowsTheChosenStrategy, TestChosenPaidAccount, TestOrchestrationBuiltinAccountSettings |
| 34 | Account routing | 5 | I | Pins are never replaced | done: TestAutoAccountGoesOnWithTheNextPlan, TestPinnedAccountIsNeverReplaced, TestAutoAccountSpreadsEqualAccounts, TestWaitingStepStartsWhenTheQuotaIsBack, TestAutoNeverPicksAPaidAccount, TestRecoveryKeepsTheAccountOfTheStage |
| 35 | Device placement | 5 | P | No Auto | done: TestBestPlace, TestAutoDeviceUsesALinkedLaptopAndComesBack, TestInputsAreWhereTheyWereMade. The GPU is not measured; the accounts of a linked laptop are not known here |
| 36 | Artifact distribution | 4 | P | Git bundles only; no digest check | done: TestLargeCopiesGoOnAfterABreak, TestReceivedPartsTrustNothing, TestResultIsHereBeforeTheOtherLaptopCleansUp. Tested with simulated laptops |
| 37 | Retention | 4 | M | | done: TestCleanupAfterSevenDays, TestCleanupLeavesUnfinishedWork, TestKeepWorkspaceAction, TestCleanupKeepsTheBranchOfAResult |
| 38 | Follow-ups | 4 | C | `reopen` and `request_evidence` changed a Done task | done: TestFollowUpIsOneNewTask, TestReopenOfDoneTaskMakesAFollowUp, TestDoneTaskIsFinal, TestOptionalProofOfADoneTask |
| 39 | Inheritance | 4 | M | | done: TestFollowUpInheritsWhatStillHolds |
| 40 | Automatic learning | 5 | P | Saved only "Completed X" | done: TestOnlyVerifiedAndSafeFactsAreLearned, TestNoPartOfANoteCarriesPrivateData, TestNotesRefuseSecretsAndContacts, TestOwnerEditsAndDeletesNotes, TestTaskThatEndsWithKeptStepsIsLearnedFrom, TestProjectWithoutSharedMemorySaysSo. A project without shared memory learns nothing, and the activity says so. Client data is found by its form only: e-mail addresses, phone numbers and usual ways to write a password or key. A name is not found |
| 41 | Knowledge versions | 5 | M | | done: TestLearningReplacesAndKeepsTheHistory, TestOwnerDecisionWinsAndAContradictionIsMarked, TestObservedStateDoesNotReplaceADecision |
| 42 | Retrieval | 5 | M | | done: TestNextTaskStartsWithTheKnowledge, TestKnowledgeStaysInItsProjectAndIsBounded, TestMemoryHookOfAProjectTask |
| 43 | Immediate Pause | 2 | M | | done: TestPauseStopsEveryStepAndResumeGoesOn, TestPauseKeepsALateResultAndSurvivesARestart, TestResumeEndsATaskThatFinishedInThePause, TestPauseAndKeepInChat |
| 44 | Important events only | 6 | P | One notice per state; duplicates after a restart not tested | done: TestMissedNoticesComeAtTheNextStart, notices_test.go |
| 45 | Final report | 6 | P | | done: TestMissedNoticesComeAtTheNextStart, TestMarketingScenario, task-plan.test.tsx |
| 46 | Activation | 3 | I | Intent check, one task per turn | done: TestActivationWaitsForConsent, TestExplicitRequestActivates, TestFollowUpInChatUsesThePlanEdit |
| 47 | Planning depth | 3 | P | | done: TestPlanningFollowsTheChosenStrategy, TestPlanPromptIsForProjectTasks |
| 48 | Progressive refinement | 3 | M | One draft, at most 12 steps, before any work | done: TestPlanGrowsOverSeveralDrafts, TestReadyWorkRunsWhileTheNextPartIsPlanned, TestALeadCannotPlanWithoutEnd |
| 49 | Scope-based approval | 3 | P | | done: TestLaterPartUnderAskFirst, TestLeadAsksTheOwnerForMaterialChanges, TestAnExternalStepWaitsForTheOwner, TestApprovedStepAllowsNoExternalAction, TestPlanApprovalNamesTheExternalSteps, TestPlanApprovalNamesTheSources, TestChangedInputSourceAsksAgain, TestOtherChangesKeepThePermission, TestPermissionSeesThroughProofAndSkippedSteps, TestReviewExtraRewire, TestReviewPendingAddition, TestReviewProducerContractShown, TestReviewSiblingArtifact, TestPermitHoldsWhatTheQuestionSays, TestOpenProposalFollowsItsInputs, TestSwappedSourceOfASourceAsksAgain, TestPlanApprovalHoldsTheContentThatIsThere, TestPermissionCoversAllTextsOfTheStep, TestAgentsChangeNoTermsOfAnAllowedAction, TestEarlierYesDoesNotCoverOtherTerms, TestApprovedProposalAllowsOnlyWhatItNames, TestLinkedLaptopAllowsNoExternalAction, TestAgentsDoNotSteerAnExternalStep, TestLeadAnswersNothingForAnExternalStep. Only a step that is marked as external has this protection |
| 50 | Question resolution | 2 | P | A question went to the lead without contracts or earlier answers | done: TestAnsweredQuestionIsNotAskedAgain, TestLeadChangesTheApproachOnce |
| 51 | Automatic restart | 2 | P | | done: TestFinishedStepsSurviveARestart, TestLostDispatchAnswerNeverStartsTwoWriters, TestRestartAsksAboutEveryUncertainAction, TestLostPublishAnswerIsNotRepeated, TestPublishingIsNotRepeatedWhenItsInputChanged, TestNothingRepeatsAnExternalStepByItself, TestConfirmedActionIsNotAskedAgain, TestStrayFileKeepsTheCommitOfTheOwner, TestChangedActionAsksAgain, TestPermissionIsWhatTheQuestionShowed, TestPermissionHoldsTheResultThatIsPublished, TestChatApprovesThePlanOnly, TestAuditContractViaArtifact, TestAuditPublishPending, TestAuditTermsVisible, TestExternalStepThatNeverStartedIsNotReconciled, TestRejectedResultGoesToTheStepBeforeTheAction, TestStopOnALostLaptopNeverStartsASecondWriter |
| 52 | Priority | 5 | M | | done: TestPriorityOrdersFutureSlots, TestLowPriorityDoesNotStarve, TestSetPriority, TestPriorityInChat |
| 53 | Adaptive grouping | 6 | M | | done: TestLargeGraphRunsEveryStepOnce, task-plan-model.test.ts |

## What still has a limit

- **6, 26:** Claude Code and Lana agents cannot start other agents. Other CLI tools read this rule in the prompt only.
- **8:** Only Claude Code continues its earlier session. Other tools get the handover and the files.
- **12:** macOS uses the measured CPU use, averaged over three seconds, and the load average only while there is no fresh measurement. Linux still uses the load average.
- **15, 37:** `restore_artifact` works for folders without Git. Unpushed results in a folder with many repositories are not cleaned.
- **35:** The GPU is not measured. This laptop does not know whether the active account of a CLI tool on a linked laptop costs money.
- **36:** Transfers are tested with simulated laptops, not with two real ones.
- **30:** An owner who names the lead as reviewer only in the request of a drafted task is asked once more.
- **40:** Client data is recognized as e-mail addresses and phone numbers only. A project without shared memory learns nothing until the owner runs `lana memory init`; the activity of the task says so.
- **46:** A suggestion to make a task, which waits for consent in a chat, is lost when Lana restarts.
- **49:** A step counts as external when the lead or the owner marks it so.

## Final checks

The base is committed as `17964da5` and `b0be9222` on `feature/lana-tasks`. A review by the owner then found four defects (a repeated external action, an approval that allowed too much, a paid account from the pool, private data in a note), and later reviews found more of the same kinds. The fixes and their regression tests are on top of it.

On 29 December 2026, with the fixes: `internal/orchestration` 466 tests, all other Go packages, `golangci-lint` without findings, race runs of the new tests, `go vet` for Linux, web typecheck, lint and 2266 web tests. A browser run against a test daemon with a fake model changed the contract with `record_artifact`, `edit_plan` and `restore_artifact` while a plan or publish approval was open, and gave the publish step other sources with a graph edit: the card followed each time, the earlier answers were refused, and the worker got the text of the approved card.

Later on 29 December 2026, after five fixes from a live test by chat (`6e5023a4`): `internal/orchestration` 467 tests, all other Go packages, `golangci-lint` without findings, `go vet` for Linux, web typecheck, lint and 2269 web tests.

"done" in the table means that the named tests pass. It does not mean that every decision ran end to end with real tools. The live runs below cover a part of them, and linked laptops were only simulated.

`TestRepairContinuesTheClaudeConversation` failed once in a run of the owner. It did not fail again here, also not under load. A Git call that fails for a moment gave the same symptom, because the step then lost its worktree. That is fixed and tested, but nobody could confirm that it was the cause.

Live with a scratch daemon and `commandcode/deepseek/deepseek-v4.1-flash`: a coding task with pause and a daemon restart (NOT-1), a campaign as a follow-up with an approval and a daemon killed during its external step (NOT-2), and a landing page on a board with Design and Code, sent back once and then approved (NOT-4). With a fake model: a video production of 21 steps planned in two parts, with a step that failed twice. Browser: light desktop, light phone, dark phone, offline and frozen tab, keyboard and reduced motion.

After the fixes, with a fake model on a scratch daemon: the approval of a design started neither the publishing nor the mail, a contract that changed while publishing led to a question and not to a second run, also after a restart of the daemon, and "do it again" ran once more.

## Test baseline

On `9843bb0c`: `internal/orchestration` 239 tests, `store`, `web` and `tools` pass; web UI typecheck, lint and 257 tests pass.
