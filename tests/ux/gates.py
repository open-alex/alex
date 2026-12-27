"""Translate go test -json into a release-gate receipt. A skip never counts as a pass.

  --part            the events of one part of go-tests.sh, which cannot have every gate
  --without NAMES   tests that may be skipped here because what they need is not installed

A test that only one system can do says so when it skips: "only on darwin". Elsewhere
that is accepted, and listed under "elsewhere". There it has to run.
"""
import argparse
import json
import re
import sys
from pathlib import Path

parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
parser.add_argument("out", type=Path)
parser.add_argument("--part", action="store_true")
parser.add_argument("--without", nargs="+", default=[])
args = parser.parse_args()
out = args.out
milestones = {
    "v0.1": [f"G{i:02d}" for i in range(1, 13)],
    "v0.2": ["G21", *[f"G{i}" for i in range(23, 29)]],
    "v0.3": ["G22", "G31", "G32", "G34", "G35"],
}
required = {key: [] for group in milestones.values() for key in group}
required.update({key: [] for key in (
    "ReplayClaude", "ReplayCodex", "ReplayAgy", "ReplayPi",
)})
extra = {
    "TestProjectProofBoundary":"RepositoryProof",
    "TestRecognitionOwnerScope":"RepositoryOwner",
    "TestProjectAgentProposal":"ProjectRepositoryAgent",
    "TestMetadataOnlyProjectLinks":"ProjectMetadataOnly",
    "TestConfigurationDiscovery": "V05_ConfigDiscovery",
    "TestMeetingFromTheGreetingToTheProfile": "MeetOwner",
    "TestMeetingRefusedSkippedOrLeftAlone": "MeetConsent",
    "TestReadingGoesOnWhateverHappensToADevice": "MeetDevices",
    "TestMeetingAgainKeepsWhatIsThere": "MeetAgain",
    "TestWhatHeTookOutIsNotOfferedAgain": "MeetTakenOut",
    "TestWhatHeSaysWhileTheDraftIsWrittenWaitsForATurnOfItsOwn": "MeetSpeaksMeanwhile",
    "TestStoppingTheDraftLeavesItToHim": "MeetStop",
    "TestADraftHandedOverStaysADraft": "MeetHandOver",
    "TestTheDraftIsWrittenByOneThatCanBeHeldToIt": "MeetOneTool",
    "TestEverySentenceOfTheMeetingComesWithWhatItIsFor": "MeetGoesOnAsking",
    "TestAProfileOfAnEarlierVersionStaysAsItIs": "MeetUpgrade",
    "TestWordsTypedWhileClaudeWorksCount": "HistoryMeanwhile",
    "TestCodexMakesWayForATurnWithOneTool": "OneToolCodex",
    "TestATurnWithOneToolHasNoOther": "OneToolOnly",
    "TestAskOnceLeavesTheOwnersToolsOut": "AskOnceToolless",
    "TestHistoryIsHandedOutOnlyWhileTheHubAgrees": "HistoryConsent",
    "TestOnlyWhatTheOwnerTypedInEitherToolByTime": "HistoryOwnWords",
    "TestKeysAndContactsNeverLeaveTheDevice": "HistoryMask",
    "TestRepositoryIdentityWorktreeAndNativeUsage": "RepositoryIdentity",
    "TestRepositoryMapMultipleNodes": "RepositoryMap",
    "TestRepositoryWatchAcrossNode": "RepositoryWatch",
    "TestOwnerWordsReachTheProfile": "ProfileSources",
    "TestRepositoryScanScope": "RepositoryScan",
    "TestRepositoryImportIdempotence": "RepositoryImport",
    "TestPrivateConnectorContextNeverShown": "PrivateContext",
    "TestPreferenceModelBudget": "PreferenceBudget",
    "TestPreferenceReviewScopeAndRevocation": "PreferenceReview",
    "TestFeishuTwoBotsBoundaries": "ScopedBotDelivery",
    "TestFeishuAttachmentsUseOriginatingApplication": "BotAttachments",
    "TestBoundedProcess": "ExtensionProcess",
    "TestExtensionDraftAndDeny": "ExtensionDraft",
    "TestTransports": "ConnectorTransports",
    "TestConnectionScopeAndRevisions": "ConnectorRevocation",
    "TestSkillArchiveAndRollback": "SkillArchive",
    "TestScopedSkillSourceAndTextHarnesses": "SkillSources",
    "TestGovernanceExpirationAndRestore": "KnowledgeExpiry",
    "TestRefuseRestoreAfterForget": "ProtectForgotten",
    "TestHTTPSOwnerSettings": "HTTPSOwnerSettings",
    "TestManagedCodexHome": "ManagedCodexHome",
    "TestManagedSkillLibrary": "ManagedSkillLibrary",
    "TestIncrementalKnowledgePatrol": "KnowledgePatrol",
    "TestCorrectedKnowledgeSurvivesRebuild": "KnowledgeRebuild",
    "TestKnowledgeUndoAndScope": "KnowledgeUndo",
    "TestForgottenKnowledgeStartsCleanSession": "KnowledgeSession",
    "TestRestoredKnowledgeUsesCorrectedVersion": "KnowledgeRestore",
    "TestWhoAmIReachesTheModelWithTheFacts": "IdentityFacts",
    "TestWhoAmIFromTheWeb": "IdentityWeb",
    "TestFeishuContinueSkipsQuestionsAlexAnswered": "FeishuContinue",
    "TestNobodyElseCanUseTheOwnersRequests": "OwnerRequestScope",
    "TestOwnerStartsTheSameWorkFromEverywhere": "OwnerEntriesEqual",
    "TestNobodyElseGetsWhatTheOwnerGets": "OwnerEntriesScope",
    "TestSharedConversationIsNotTheOwnersAlone": "OwnerEntriesShared",
    "TestManagedInstructionsSwitch": "ManagedInstructionVersion",
    "TestInstructionsNotSelectedByClient": "ManagedInstructionScope",
    "TestCodexNamedPermissions": "Alex3_CodexDefault",
    "TestCodexDarwinLaunchResolvesOnlyTheHelper": "Alex3_CodexHelper",
    "TestTierRespectsDefaultNodeAndSessionAffinity": "Alex3_TierPlacement",
    "TestAlexCredentialPreviews": "Alex3_Redactions",
    "TestPrivateWebProtectsOwner": "Alex3_PrivateWeb",
    "TestMCPGatewayRemoteFSAndDaemonEndToEnd": "RemoteFS",
    "TestDMVerifiedReplayWithStaleTitle": "VerifiedDM",
    "TestScenariosV02/IntakeRouter": "IntakeRouter",
    "TestUndoPutsTheFilesBack": "GitUndo",
    "TestScenariosV04Ops/SchemaV1ToV6Idempotent": "V04_Schema",
    "TestScenariosV04Ops/WireAndRESTStability": "V04_WireREST",
    "TestScenariosV04Ops/P1_BudgetDailyCapPausesAutomaticWork": "V04_Budget",
    "TestScenariosV04Ops/P1_FeishuSaysItCannotHear": "V04_VoiceAnswer",
    "TestScenariosV04Ops/V04_RSIPatrolAsksForNothing": "V04_RSI",
    "TestOldPatrolRequestsAreWithdrawn": "V04_RSIWithdrawn",
    "TestScenariosV04Ops/V04_LitestreamConfigExcludesSAG2": "V04_LitestreamConfig",
    "TestSAG2PipelineLinksVisibilityDegradationAndGovernance": "V04_SAG2Pipeline",
    "TestHubBackupMovesPersonalData": "V04_PortableBackup",
    "TestAcceleratedSoak72hSimulated": "SimulatedSoak",
    "TestScenariosV04Ops": "V04_Ops",
    "TestScenariosV04SAG2": "V04_SAG2",
    "TestMissionReviseGoalCLI": "ReviseCLI",
    "TestMissionReviseFields": "ReviseFields",
    "TestMissionReviseGoalEntrypoints/instruct": "ReviseInstruct",
    "TestMissionReviseGoalEntrypoints/mcp": "ReviseMCP",
    "TestMissionProgress": "ProgressStates",
    "TestMissionProgressHistory": "ProgressHistory",
    "TestMissionProgressManualAfterReady": "ProgressCorrection",
    "TestAdvanceControl": "AdvanceControl",
    "TestAdvancePromptIncludesOwnerDecision": "AdvanceDecision",
    "TestAdvanceDurableWork": "AdvanceDurability",
    "TestAdvanceStops": "AdvanceStops",
    "TestAdvanceRequiresEvidence": "AdvanceEvidence",
    "TestMissionLinksExistingConversation": "MissionLinks",
    "TestRestoredMissionQueueRequiresReview": "RestoreQuarantine",
    "TestRecoverMissionMailboxes": "MissionRecovery",
    "TestCompletionWakesSlotAndDirectory": "SlotWakeup",
    "TestApprovalWaitsForFreeSlot": "ApprovalQueue",
    "TestCacheVerifiedDMNoReplayOfTimelineOrProfile": "CacheDM",
    "TestCacheCountersAcrossAdaptersAndRange": "CacheUsage",
    "TestRemoteGateOnRealListeners": "V05_ReadOnly",
    "TestRemoteWebIdentityAndRevocation": "V05_RemoteIdentity",
    "TestEventStreamBackpressure": "V05_StreamBursts",
    "TestNativeTerminalReceipts": "V05_NativeReceipt",
    "TestInterruptedTurnContract": "InterruptedTurn",
    "TestHubDoesNotGrow": "HubSize",
    "TestCodexDrainsNativeFailureAfterClosedInput": "V05_NativeLimit",
    "TestPublicProgressBoundaries": "V05_PublicProgress",
    "TestJournalProgressUsesOnlyAcknowledgedPublicText": "V05_History",
    "TestWorkspaceApprovals": "V05_ApprovalScope",
    "TestClaudeWorkspaceOnlyEditsVerifiedCheckout": "V05_Edits",
    "TestClaudeWorkspaceFiltersNativeSettingsAndUsesPrivateContext": "V05_SettingsScope",
    "TestGrantedNodeAdvertisesOnlyContainedTools": "V05_ExecutorBoundary",
    "TestInstructionsMigrateOnceInFIFOOrder": "V05_Instructions",
    "TestTriggerOverlapSurvivesReopenAndSettlesOnce": "V05_TriggerRecovery",
    "TestProjectPolicyRequiresRegisteredRepoAndRejectsAmbiguity": "V05_Project",
    "TestOneHourQuestionAfterRestartAndExtension": "V05_Stall",
    "TestOwnerInterventionRacesCondition": "V05_Intervention",
    "TestWaitHistorySeparatesCompletionFromIntervention": "V05_ConditionHistory",
    "TestWaitActionPreservesWorkOnEitherSide": "V05_WaitAction",
    "TestHandoverIdentifiesSeparateRepliesWithTheSameTitle": "V05_HandoverTimes",
    "TestWaitForMissionUsesDependencyNameInUserText": "V05_DependencyLabels",
    "TestLegacyWakeAttributionNeedsMatchingDispatch": "V05_WakeAttribution",
    "TestLegacyWaitDisplaysItsSubjectAndActualOutcome": "V05_LegacyWait",
    "TestSidebarRetainsOldWorkAndApprovals": "V05_Sidebar",
    "TestProgressDistinguishesReplyIdleAndInterruption": "V05_PassiveProgress",
    "TestRegisteredConditionProbe": "V05_Probe",
    "TestIndependentThreeHiddenChecks": "V05_IndependentTests",
    "TestRepairReceivesFirstDiagnostic": "V05_RepairDiagnostic",
    "TestDeliveryChecklistUsesFullPolicy": "V05_Checklist",
    "TestRevisedGoalNeverReplaysOldRepair": "V05_Supersede",
    "TestClaimSurvivesDisconnectedCaller": "V05_Claim",
    "TestFilesOfOthersStayAsTheyAre": "V05_RepairScope",
    "TestThreadChronologyWithinOneSecond": "V05_MessageOrder",
    "TestManualInstructionReplacesWaitExactlyOnce": "V05_ManualResume",
    "TestOwnerReceiptUsesRevisionAfterClockAdvance": "V05_DecisionRecord",
    "TestRegressionProbeNeedsMatchingVersionAndArtifact": "V05_CI",
    "TestStageGitProbeReadsActualTarget": "V05_Branch",
    "TestWaitForReleaseNeedsEvidence": "V05_ReleaseWait",
    "TestReleaseWaitRechecksOpenTasks": "V05_ReleaseRecheck",
    "TestDeliveryVerdictFollowsTaskUpdates": "V05_TaskUpdates",
    "TestDeliveryRequiresCurrentDistinctChecks": "V05_DistinctChecks",
    "TestVerifiedDMProgressMatchesWebWithoutModel": "V05_PrivateSummary",
    "TestProgressSummaryAccountsForEveryLane": "V05_SummaryOverflow",
    "TestProgressSummaryKeepsDuplicateChatsDistinct": "V05_SummaryIdentity",
    "TestProgressAfterGoalRevision": "V05_CurrentGoal",
    "TestProgressAcrossInFlightRevision": "V05_PreviousGoal",
    "TestOnlyRealControlInputsReceiveAttribution": "V05_ControlMessages",
    "TestUnreachableWaitAsksOwnerAtOnce": "V05_BlockedCondition",
    "TestOnlyOneJobPerNodeDuringSelfUpgrade": "V05_ReleaseSerial",
    "TestInterruptedCheckRevalidatesSameSnapshotOnce": "V05_Recheck",
    "TestNodeInterruptedCheckRequiresOriginalDigest": "V05_CheckDigest",
    "TestRepairSkipsPassingGoOutput": "V05_RepairLog",
    "TestMissionProgressCompletionNeedsDeliveryReceipts": "V05_CLIReceipt",
    "TestResumeRequiresTheSamePolicyAndGoal": "V05_ResumeScope",
    "TestCIWaitResumesOriginalThreadOnce": "V05_CIReceipt",
    "TestConditionRespectsInquiryScopeAfterRestart": "V05_InquiryWake",
    "TestAutoCloseRequiresVerifiedDelivery": "V05_StoreReceipt",
    "TestProjectJobRequiresNodeGrant": "V05_NodeGrant",
    "TestProjectDeliveryReceipts": "V05_DeliveryReceipt",
    "TestHostedMissionKeepsTheOwnersMilestones": "V05_ProjectDefaults",
    "TestProjectReleaseEvidence": "V05_ReleaseEvidence",
    "TestUpgradeAndRollbackOfNewerDatabase": "V05_Rollback",
    "TestUpgradeRejectsDifferentBinaryAndPaths": "V05_ReleaseBoundary",
    "TestReleaseBadVersionStaysAndTheFixFollows": "ReleaseHotfix",
    "TestReleaseFinishesAfterBeingKilled": "ReleaseResume",
    "TestReleaseInterruptedLeavesTheStationUp": "ReleaseInterrupt",
    "TestReleaseUpdatesTheOtherDevice": "ReleaseOtherDevice",
    "TestNewProgramBacksUpAnOlderRunningDatabase": "ReleaseReadOnlyBackup",
    "TestStopVoidsWhatTheTurnAsked": "StopVoidsApproval",
    "TestStopOutranksApprovalOnTheWayToClaude": "StopOutranksApproval",
    "TestEveryAnswerReachesTheDevice": "ApprovalDelivery",
    "TestFinishedTurnVoidsWhatTheDeviceAsked": "ApprovalOfFinishedTurn",
    "TestFeishuCardShowsWhatIsApproved": "ApprovalContent",
    "TestRequestLeavesTheDeviceMasked": "ApprovalMasked",
    "TestWordsTheRunningTurnDidNotTake": "SteerDelivery",
}
required.update({key: [] for key in extra.values()})
milestones["v0.4"] = [key for key in extra.values() if key.startswith("V04_")]
milestones["v0.5"] = [key for key in extra.values() if key.startswith("V05_")]
milestones["v3.0"] = [key for key in extra.values() if key.startswith("Alex3_")]
skipped = []
failed = []
elsewhere, bound = [], {}
listed, ended = set(), set()
sys.stdin.reconfigure(errors="replace")
with (out / "go-events.jsonl").open("w") as events:
    for line in sys.stdin:
        try:
            record = json.loads(line)
            action, package, name = record["Action"], record.get("Package"), record.get("Test", "")
            if action == "listed" and not (package and name):
                raise ValueError(line)
        except (ValueError, TypeError, KeyError):
            # Something else spoke here. What it cut off or left out is not known.
            print(line, end="")
            failed.append("no test event: " + line.strip()[:300])
            continue
        if action == "listed":
            listed.add((package, name))
        if action == "output":
            if only := re.search(r"_test\.go:\d+: only on (\w+)", record.get("Output", "")):
                bound[package, name] = only[1]
            if not name or record.get("Output","").startswith(("--- FAIL", "    ", "panic:", "WARNING:")):
                print(record.get("Output", ""), end="")
            continue
        if action not in {"pass", "skip", "fail"}:
            continue
        events.write(line)
        if name and "/" not in name:
            if (package, name) in ended:
                failed.append(f"{package}.{name} ended more than once")
            ended.add((package, name))
        if action == "skip" and name:
            skipped.append(name)
            if bound.get((package, name), sys.platform) != sys.platform:
                elsewhere.append(name)
        if action == "fail":
            failed.append(name or record.get("Package"))
        if action != "pass":
            continue
        if name in extra:
            required[extra[name]].append(name)
        if name.startswith("TestReplay"):
            for key in ("Claude", "Codex", "Agy", "Pi"):
                if name.startswith("TestReplay" + key):
                    required["Replay" + key].append(name)
        if record.get("Package") == "github.com/open-alex/alex/tests/e2e" and name.startswith("TestScenarios") and name.count("/") == 1:
            for gate in re.findall(r"(?:^|_)G([0-9]{2})(?=_|$)", name.split("/")[1]):
                key = "G" + gate
                if key not in required:
                    failed.append("unknown scenario " + key)
                else:
                    required[key].append(name)
missing = [k for k, v in required.items() if not v]
if not any("three_failure" in n for n in required["G06"]):
    missing.append("G06_auto_pause")
if not any(n.startswith("TestScenariosS/") for n in required["G06"]):
    missing.append("G06_watchdog")
if args.part:
    missing = []
else:
    failed += [f"{name} was not run" for _, name in sorted(listed - ended)]
if not listed:
    failed.append("the tests were not listed")
# These need a real model or executor, and have it in their names; tests/live runs them on purpose.
live = re.compile(r"TestLive|TestScenariosLive$|TestAskOnceLive$")
unexpected = sorted(n for n in set(skipped) - set(elsewhere) if not live.match(n.split("/")[0]) and n not in args.without)
report = dict(scope="offline", tests=len(listed), ended=len(ended), milestones=milestones, passed=required, skipped=skipped, elsewhere=elsewhere, unexpected=unexpected, missing=missing, failed=failed)
(out / "gates.json").write_text(json.dumps(report, ensure_ascii=False, indent=2))
print(len(listed), "Go tests,", len(ended), "came to an end" + (" in this part" if args.part else ""))
print("Gate receipt", out / "gates.json", "missing", missing, "failed", failed, "skipped", skipped, "unexpected", unexpected)
if missing or failed or unexpected:
    sys.exit(1)
