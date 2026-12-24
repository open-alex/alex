"""Translate go test -json into a release-gate receipt. A skip never counts as a pass."""
import json
import re
import sys
from pathlib import Path

out = Path(sys.argv[1])
milestones = {
    "v0.1": [f"G{i:02d}" for i in range(1, 13)],
    "v0.2": ["G21", *[f"G{i}" for i in range(23, 29)]],
    "v0.3": ["G22", *[f"G{i}" for i in range(31, 36)]],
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
    "TestGeneratedProfileSources": "ProfileSources",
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
    "TestGitTurnSnapshotAndUndoRef": "GitUndo",
    "TestScenariosV04Ops/SchemaV1ToV6Idempotent": "V04_Schema",
    "TestScenariosV04Ops/WireAndRESTStability": "V04_WireREST",
    "TestScenariosV04Ops/P1_BudgetDailyCapPausesAutomaticWork": "V04_Budget",
    "TestScenariosV04Ops/P1_FeishuAudioDeferredPlaceholder": "V04_AudioPlaceholder",
    "TestScenariosV04Ops/V04_RSIPatrolGatedByApproval": "V04_RSI",
    "TestDailyPatrolSurvivesRestartAndExpiry": "V04_RSIRestart",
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
    "TestRepairStateCannotAdoptForeignChanges": "V05_RepairScope",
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
    "TestHostedMissionCapturesProjectDefaultsOnlyAtCreation": "V05_ProjectDefaults",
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
with (out / "go-events.jsonl").open("w") as events:
    for line in sys.stdin:
        record = json.loads(line)
        action = record.get("Action")
        name = record.get("Test", "")
        if action == "output":
            if not name or record.get("Output","").startswith(("--- FAIL", "    ", "panic:", "WARNING:")):
                print(record["Output"], end="")
            continue
        if action not in {"pass", "skip", "fail"}:
            continue
        events.write(line)
        if action == "skip" and name:
            skipped.append(name)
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
# These need a real model or executor; tests/live runs them on purpose.
live = {"TestScenariosLive", "TestLive", "TestLivePlaces", "TestLiveOpenConversation", "TestAskOnceLive"}
unexpected = sorted(n for n in set(skipped) if n.split("/")[0] not in live)
report = dict(scope="offline", milestones=milestones, passed=required, skipped=skipped, unexpected=unexpected, missing=missing, failed=failed)
(out / "gates.json").write_text(json.dumps(report, ensure_ascii=False, indent=2))
print("Gate receipt", out / "gates.json", "missing", missing, "failed", failed, "skipped", skipped, "unexpected", unexpected)
if missing or failed or unexpected:
    sys.exit(1)
