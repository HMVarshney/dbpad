import { useState } from "preact/hooks";
import { setProfilePassword } from "../api";
import { profiles } from "../state/store";
import { fetchProfiles } from "../api";
import type { Profile } from "../types";
import { Modal } from "./Modal";
import { passwordStoreName } from "../platform";

export function PasswordDialog({ profile, onClose }: { profile: Profile; onClose: () => void }) {
  const [passwordText, setPasswordText] = useState("");
  const [saving, setSaving] = useState(false);
  const [errorMessage, setErrorMessage] = useState("");

  const save = async () => {
    setSaving(true);
    setErrorMessage("");
    try {
      await setProfilePassword(profile.id, passwordText);
      profiles.value = await fetchProfiles();
      onClose();
    } catch (requestError) {
      setErrorMessage(requestError instanceof Error ? requestError.message : String(requestError));
      setSaving(false);
    }
  };

  return (
    <Modal title={`Password for ${profile.name}`} onClose={onClose}>
      <form onSubmit={(submitEvent) => { submitEvent.preventDefault(); void save(); }}>
        <p class="mb-2 text-fg-muted">Stored in your {passwordStoreName}. {profile.user}@{profile.host}:{profile.port}</p>
        <input autoCapitalize="off" autoCorrect="off" spellcheck={false}
          type="password"
          autoFocus
          value={passwordText}
          onInput={(inputEvent) => setPasswordText(inputEvent.currentTarget.value)}
          class="w-full rounded border border-control bg-field px-2 py-1 outline-none focus:border-accent focus:ring-1 focus:ring-accent"
        />
        {errorMessage && <p class="mt-2 text-danger">{errorMessage}</p>}
        <div class="mt-3 flex justify-end gap-2">
          <button type="button" class="btn-secondary" onClick={onClose}>Cancel</button>
          <button type="submit" class="btn-primary" disabled={saving || !passwordText}>Save</button>
        </div>
      </form>
    </Modal>
  );
}
