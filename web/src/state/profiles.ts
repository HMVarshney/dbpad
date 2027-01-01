import { signal } from "@preact/signals";
import {
  closeSession, createProfile, deleteProfile, fetchProfiles, testProfile, updateProfile,
} from "../api";
import type { ConnectionTestResult, Profile, ProfileSubmission, TestSubmission } from "../types";
import { alertDialog, confirmDialog } from "./dialogs";
import { forgetExplorerProfile } from "./explorer";
import { startNewConsole } from "./consoles";
import { closeTabsForProfile } from "./tabActions";
import {
  editorTabs, finishColumnFilterMigration, profiles, profilesLoaded, removeTab, runtimeFor,
} from "./store";
import { cancelBatchesForProfile } from "./batchRunner";

/** The connection form: `null` = closed, `{ profile: undefined }` = new connection. */
export interface ConnectionFormRequest {
  profile?: Profile;
  /** Pre-fill from this profile but create a new one (Duplicate). */
  duplicateOf?: Profile;
}
export const connectionForm = signal<ConnectionFormRequest | null>(null);

export function openNewConnectionForm(): void {
  connectionForm.value = {};
}

/** Drops persisted editor tabs whose profile no longer exists (and their saved SQL). */
export function dropStaleTabs(): void {
  const knownProfileIds = new Set(profiles.value.map((profile) => profile.id));
  for (const editorTab of editorTabs.value) {
    if (knownProfileIds.has(editorTab.profileId)) continue;
    removeTab(editorTab.id);
    void closeSession(editorTab.id).catch(() => undefined);
  }
}

/** Loads profiles from the server, then prunes tabs of profiles that are gone. */
export async function reloadProfiles(): Promise<Profile[]> {
  const fetchedProfiles = await fetchProfiles();
  profiles.value = fetchedProfiles;
  profilesLoaded.value = true;
  dropStaleTabs();
  finishColumnFilterMigration();
  return fetchedProfiles;
}

export const importUrlsOpen = signal(false);

/** Creates each connection; returns what went wrong, one line per connection that was not created. */
export async function importConnections(submissions: readonly ProfileSubmission[]): Promise<string[]> {
  const failures: string[] = [];
  // one at a time: each password is a Keychain write
  for (const submission of submissions) {
    try {
      await createProfile(submission);
    } catch (requestError) {
      failures.push(`${submission.name}: ${requestError instanceof Error ? requestError.message : String(requestError)}`);
    }
  }
  await reloadProfiles();
  return failures;
}

/**
 * Only creates: the form has more to save before the list is reloaded and a console opens, and it must learn the
 * new id even when one of those fails, so that saving again does not create a second connection.
 */
export function createConnection(profileSubmission: ProfileSubmission): Promise<Profile> {
  return createProfile(profileSubmission);
}

export async function openFirstConsole(createdProfile: Profile): Promise<void> {
  await startNewConsole(createdProfile);
}

/** Does not reload the list: the form does, once everything it has to save is saved. */
export async function updateConnection(profileId: string, profileSubmission: ProfileSubmission): Promise<Profile> {
  cancelBatchesForProfile(profileId);
  const updatedProfile = await updateProfile(profileId, profileSubmission);
  // the server may have dropped its cached listings (different server); the next expand fetches again
  forgetExplorerProfile(profileId);
  for (const editorTab of editorTabs.value) {
    if (editorTab.profileId !== profileId) continue;
    // the server restarted the session: any open transaction was rolled back
    runtimeFor(editorTab.id).settingsChangedNotice.value = true;
    runtimeFor(editorTab.id).inTransaction.value = false;
  }
  return updatedProfile;
}

/** Asks for confirmation, deletes the profile on the server, then closes its tabs. Returns false when cancelled. */
export async function deleteConnection(profile: Profile): Promise<boolean> {
  const confirmed = await confirmDialog({
    title: "Delete connection",
    message: `Delete ${profile.name}? Open tabs on it will be closed and any open transaction rolled back. Its consoles are moved to the trash folder.`,
    confirmLabel: "Delete",
    destructive: true,
  });
  if (!confirmed) return false;
  try {
    cancelBatchesForProfile(profile.id);
    await deleteProfile(profile.id);
  } catch (requestError) {
    await alertDialog({
      title: "Could not delete connection",
      message: requestError instanceof Error ? requestError.message : String(requestError),
    });
    return false;
  }
  closeTabsForProfile(profile.id);
  forgetExplorerProfile(profile.id);
  await reloadProfiles();
  return true;
}

export function testConnection(testSubmission: TestSubmission): Promise<ConnectionTestResult> {
  return testProfile(testSubmission);
}
