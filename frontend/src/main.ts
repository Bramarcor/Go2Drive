import "@wailsio/runtime";
import { Events } from "@wailsio/runtime";

import * as UI from "../bindings/go2drive/internal/ui/service";
import type { Config } from "../bindings/go2drive/internal/config/models";
import type { DetectedBrowser } from "../bindings/go2drive/internal/browser/models";

interface UpdateRelease {
  version: string;
  name?: string;
  notes?: string;
  publishedAt?: string;
  size?: number;
}

interface UpdateProgress {
  written: number;
  total: number;
  rate?: number;
}

interface UpdateErrorInfo {
  stage: string;
  message: string;
}

interface UpdateState {
  currentVersion: string;
  state: string;
  release?: UpdateRelease | null;
  progress?: UpdateProgress | null;
  error?: UpdateErrorInfo | null;
  canSelfUpdate: boolean;
  queueBusy: boolean;
  skippedVersion?: string;
  lastCheckAt?: string;
}

const EXTENSIONS = [
  ".docx",
  ".doc",
  ".xlsx",
  ".xls",
  ".pptx",
  ".ppt",
  ".csv",
  ".ods",
  ".odt",
  ".odp",
  ".rtf",
] as const;

const $ = <T extends HTMLElement = HTMLElement>(id: string): T => {
  const el = document.getElementById(id);
  if (!el) throw new Error(`missing element #${id}`);
  return el as T;
};

const rootName = $<HTMLInputElement>("root-folder-name");
const dateEnabled = $<HTMLInputElement>("date-subfolders-enabled");
const dateMode = $<HTMLSelectElement>("date-subfolder-mode");
const dateModeField = $("date-mode-field");
const autoLegacy = $<HTMLInputElement>("auto-convert-legacy");
const singleFileMode = $<HTMLInputElement>("single-file-mode");
const singleFileFolderName = $<HTMLInputElement>("single-file-folder-name");
const singleFileFolderField = $("single-file-folder-field");
const copyLink = $<HTMLInputElement>("copy-link");
const trashLocal = $<HTMLInputElement>("trash-local");
const startWithWindows = $<HTMLInputElement>("start-with-windows");
const contextMenu = $<HTMLInputElement>("context-menu");
const sendTo = $<HTMLInputElement>("sendto-shortcut");
const extensionsGrid = $("extensions-grid");
const browserSelect = $<HTMLSelectElement>("browser-select");
const pausedToggle = $<HTMLInputElement>("paused-toggle");
const autoCheckUpdates = $<HTMLInputElement>("auto-check-updates");

const updateCard = $("update-card");
const updateStatus = $("update-status");
const updateDescription = $("update-description");
const updateRelease = $("update-release");
const updateReleaseTitle = $("update-release-title");
const updateReleaseMeta = $("update-release-meta");
const updateNotes = $<HTMLPreElement>("update-notes");
const updateProgress = $("update-progress");
const updateProgressBar = $("update-progress-bar");
const updateProgressText = $("update-progress-text");
const updateError = $("update-error");
const checkUpdateBtn = $<HTMLButtonElement>("btn-check-update");
const downloadUpdateBtn = $<HTMLButtonElement>("btn-download-update");
const installUpdateBtn = $<HTMLButtonElement>("btn-install-update");
const skipUpdateBtn = $<HTMLButtonElement>("btn-skip-update");
const manualDownloadBtn = $<HTMLButtonElement>("btn-manual-download");

const loginBtn = $<HTMLButtonElement>("btn-login");
const logoutBtn = $<HTMLButtonElement>("btn-logout");
const defaultAppsBtn = $<HTMLButtonElement>("btn-default-apps");
const clearHistoryBtn = $<HTMLButtonElement>("btn-clear-history");
const openDataBtn = $<HTMLButtonElement>("btn-open-data");
const resetIntegrationBtn = $<HTMLButtonElement>("btn-reset-integration");

const authDot = $("auth-dot");
const authTitle = $("auth-title");
const authEmail = $("auth-email");
const authHint = $("auth-hint");
const defaultAppsHint = $("default-apps-hint");
const saveIndicator = $("save-indicator");

let cfg: Config;
let browsers: DetectedBrowser[] = [];
let saveTimer: number | undefined;
let saveChain: Promise<void> = Promise.resolve();
let indicatorTimer: number | undefined;
let updateState: UpdateState | null = null;

// ---------------------------------------------------------------------------
// Tabs
// ---------------------------------------------------------------------------

function activateTab(target: string): void {
  document.querySelectorAll<HTMLButtonElement>(".tab").forEach((t) => {
    const active = t.dataset.tab === target;
    t.classList.toggle("is-active", active);
    t.setAttribute("aria-selected", String(active));
  });
  document.querySelectorAll<HTMLElement>(".panel").forEach((panel) => {
    panel.classList.toggle("is-active", panel.id === `panel-${target}`);
  });
}

document.querySelectorAll<HTMLButtonElement>(".tab").forEach((tab) => {
  tab.addEventListener("click", () => {
    const target = tab.dataset.tab;
    if (!target) return;
    activateTab(target);
  });
});

// ---------------------------------------------------------------------------
// Initialisation
// ---------------------------------------------------------------------------

async function init(): Promise<void> {
  try {
    cfg = await UI.GetConfig();
    browsers = (await UI.ListBrowsers()) ?? [];
  } catch (err) {
    console.error("failed to load configuration", err);
    setIndicator("No se pudo cargar la configuración", true);
    return;
  }

  buildExtensions();
  populateBrowsers();
  writeConfigToForm();
  bindEvents();
  updateDateModeState();
  updateSingleFileModeState();
  await refreshAuth();

  Events.On("auth:changed", () => {
    authHint.textContent = "";
    void refreshAuth();
  });
  Events.On("interception:changed", (event) => {
    const data = event.data as { paused?: boolean } | null;
    if (data && typeof data.paused === "boolean") {
      pausedToggle.checked = data.paused;
    }
  });
  Events.On("update:state", (event) => {
    const data = event.data as UpdateState | null;
    if (data) applyUpdateState(data);
  });
  Events.On("update:progress", (event) => {
    const data = event.data as UpdateProgress | null;
    if (data) applyUpdateProgress(data);
  });
  Events.On("update:open", () => {
    void UI.ConsumeUpdateFocus().catch(() => undefined);
    openUpdatesPanel();
  });

  await refreshUpdateState();
  try {
    if (await UI.ConsumeUpdateFocus()) {
      openUpdatesPanel();
    }
  } catch (err) {
    console.error("ConsumeUpdateFocus failed", err);
  }

  document.body.dataset.ready = "true";
}

function bindEvents(): void {
  rootName.addEventListener("input", scheduleSave);
  dateEnabled.addEventListener("change", () => {
    updateDateModeState();
    scheduleSave();
  });
  dateMode.addEventListener("change", scheduleSave);
  autoLegacy.addEventListener("change", scheduleSave);
  singleFileMode.addEventListener("change", () => {
    updateSingleFileModeState();
    scheduleSave();
  });
  singleFileFolderName.addEventListener("input", scheduleSave);
  copyLink.addEventListener("change", scheduleSave);
  trashLocal.addEventListener("change", scheduleSave);
  startWithWindows.addEventListener("change", scheduleSave);
  contextMenu.addEventListener("change", scheduleSave);
  sendTo.addEventListener("change", scheduleSave);

  document.querySelectorAll<HTMLInputElement>('input[name="convert-mode"]').forEach((radio) => {
    radio.addEventListener("change", scheduleSave);
  });
  document.querySelectorAll<HTMLInputElement>('input[name="overwrite-mode"]').forEach((radio) => {
    radio.addEventListener("change", scheduleSave);
  });

  extensionsGrid.addEventListener("change", scheduleSave);

  browserSelect.addEventListener("change", () => {
    const option = browserSelect.selectedOptions[0];
    if (!option) return;
    cfg.browser_binary_path = option.dataset.binary ?? "";
    cfg.browser_profile_dir = option.dataset.profile ?? "";
    scheduleSave();
  });

  loginBtn.addEventListener("click", () => void beginLogin());
  logoutBtn.addEventListener("click", () => void logout());
  defaultAppsBtn.addEventListener("click", () => void openDefaultApps());
  openDataBtn.addEventListener("click", () => void runAction(UI.OpenDataDir));
  clearHistoryBtn.addEventListener("click", () => void clearHistory());
  resetIntegrationBtn.addEventListener("click", () => void resetWindowsIntegration());
  pausedToggle.addEventListener("change", () => void togglePause());
  autoCheckUpdates.addEventListener("change", scheduleSave);

  checkUpdateBtn.addEventListener("click", () => void checkForUpdates());
  downloadUpdateBtn.addEventListener("click", () => void downloadUpdate());
  installUpdateBtn.addEventListener("click", () => void installUpdate());
  skipUpdateBtn.addEventListener("click", () => void skipUpdate());
  manualDownloadBtn.addEventListener("click", () => void openManualDownload());
}

// ---------------------------------------------------------------------------
// Form <-> config
// ---------------------------------------------------------------------------

function writeConfigToForm(): void {
  rootName.value = cfg.root_folder_name ?? "";
  dateEnabled.checked = cfg.date_subfolders_enabled;
  dateMode.value = cfg.date_subfolder_mode || "monthly";

  const convertValue = cfg.convert_to_google_format ? "google" : "original";
  document.querySelectorAll<HTMLInputElement>('input[name="convert-mode"]').forEach((radio) => {
    radio.checked = radio.value === convertValue;
  });

  autoLegacy.checked = cfg.auto_convert_legacy_formats;
  singleFileMode.checked = cfg.single_file_mode;
  singleFileFolderName.value = cfg.single_file_folder_name ?? "Archivo actual";
  copyLink.checked = cfg.copy_link_to_clipboard;
  trashLocal.checked = cfg.trash_local_after_upload;

  const overwriteValue = cfg.overwrite_modified_files ? "overwrite" : "copy";
  document.querySelectorAll<HTMLInputElement>('input[name="overwrite-mode"]').forEach((radio) => {
    radio.checked = radio.value === overwriteValue;
  });

  startWithWindows.checked = cfg.start_with_windows;
  contextMenu.checked = cfg.context_menu_enabled;
  sendTo.checked = cfg.sendto_shortcut_enabled;
  autoCheckUpdates.checked = cfg.auto_check_updates ?? true;

  const enabled = new Set(cfg.enabled_extensions ?? []);
  extensionsGrid.querySelectorAll<HTMLInputElement>("input[type=checkbox]").forEach((input) => {
    input.checked = enabled.has(input.value);
  });
}

function readFormIntoConfig(): void {
  cfg.root_folder_name = rootName.value.trim();
  cfg.date_subfolders_enabled = dateEnabled.checked;
  cfg.date_subfolder_mode = dateMode.value;

  const convert = document.querySelector<HTMLInputElement>('input[name="convert-mode"]:checked');
  cfg.convert_to_google_format = convert?.value === "google";
  cfg.auto_convert_legacy_formats = autoLegacy.checked;
  cfg.single_file_mode = singleFileMode.checked;
  cfg.single_file_folder_name = singleFileFolderName.value.trim();

  const overwrite = document.querySelector<HTMLInputElement>('input[name="overwrite-mode"]:checked');
  cfg.overwrite_modified_files = overwrite?.value === "overwrite";

  cfg.copy_link_to_clipboard = copyLink.checked;
  cfg.trash_local_after_upload = trashLocal.checked;
  cfg.start_with_windows = startWithWindows.checked;
  cfg.context_menu_enabled = contextMenu.checked;
  cfg.sendto_shortcut_enabled = sendTo.checked;
  cfg.auto_check_updates = autoCheckUpdates.checked;

  const selected: string[] = [];
  extensionsGrid.querySelectorAll<HTMLInputElement>("input[type=checkbox]").forEach((input) => {
    if (input.checked) selected.push(input.value);
  });
  cfg.enabled_extensions = EXTENSIONS.filter((ext) => selected.includes(ext));
}

function updateDateModeState(): void {
  dateModeField.classList.toggle("is-disabled", !dateEnabled.checked);
}

function updateSingleFileModeState(): void {
  singleFileFolderField.classList.toggle("is-disabled", !singleFileMode.checked);
}

function buildExtensions(): void {
  extensionsGrid.innerHTML = "";
  for (const ext of EXTENSIONS) {
    const label = document.createElement("label");
    label.className = "ext";

    const input = document.createElement("input");
    input.type = "checkbox";
    input.value = ext;

    const text = document.createElement("span");
    text.textContent = ext;

    label.append(input, text);
    extensionsGrid.append(label);
  }
}

// ---------------------------------------------------------------------------
// Browser profiles
// ---------------------------------------------------------------------------

function populateBrowsers(): void {
  browserSelect.innerHTML = "";

  for (const browser of browsers) {
    const profiles = browser.profiles ?? [];
    if (profiles.length === 0) {
      browserSelect.append(buildOption(browser.name, browser.binaryPath, ""));
      continue;
    }
    for (const profile of profiles) {
      const label = `${browser.name} — ${profile.displayName} (${profile.directory})`;
      browserSelect.append(buildOption(label, browser.binaryPath, profile.directory));
    }
  }

  if (browserSelect.options.length === 0) {
    browserSelect.append(buildOption("Predeterminado del sistema", "", ""));
  }

  const match = Array.from(browserSelect.options).find(
    (option) =>
      (option.dataset.binary ?? "") === (cfg.browser_binary_path ?? "") &&
      (option.dataset.profile ?? "") === (cfg.browser_profile_dir ?? ""),
  );
  if (match) {
    match.selected = true;
  } else {
    browserSelect.options[0].selected = true;
    cfg.browser_binary_path = browserSelect.options[0].dataset.binary ?? "";
    cfg.browser_profile_dir = browserSelect.options[0].dataset.profile ?? "";
  }
}

function buildOption(label: string, binary: string, profile: string): HTMLOptionElement {
  const option = document.createElement("option");
  option.textContent = label;
  option.dataset.binary = binary;
  option.dataset.profile = profile;
  return option;
}

// ---------------------------------------------------------------------------
// Saving
// ---------------------------------------------------------------------------

function scheduleSave(): void {
  readFormIntoConfig();
  window.clearTimeout(saveTimer);
  saveTimer = window.setTimeout(() => {
    saveChain = saveChain.then(() => saveConfig()).catch((err) => {
      console.error("save failed", err);
    });
  }, 300);
}

async function saveConfig(): Promise<void> {
  setIndicator("Guardando…");
  try {
    await UI.SaveConfig(cfg);
    setIndicator("Guardado", false);
  } catch (err) {
    console.error("SaveConfig failed", err);
    setIndicator("No se pudo guardar", true);
  }
}

function setIndicator(text: string, isError = false, hideAfter = 1600): void {
  window.clearTimeout(indicatorTimer);
  saveIndicator.textContent = text;
  saveIndicator.classList.add("is-visible");
  saveIndicator.classList.toggle("is-error", isError);
  if (hideAfter > 0) {
    indicatorTimer = window.setTimeout(() => {
      saveIndicator.classList.remove("is-visible");
    }, hideAfter);
  }
}

// ---------------------------------------------------------------------------
// Account
// ---------------------------------------------------------------------------

async function refreshAuth(): Promise<void> {
  try {
    const status = await UI.GetAuthStatus();
    const connected = status.connected;
    authDot.classList.toggle("status-dot--on", connected);
    authDot.classList.toggle("status-dot--off", !connected);
    authTitle.textContent = connected ? "Cuenta vinculada" : "Sin vincular";
    authEmail.textContent = connected
      ? status.accountEmail || "Cuenta de Google conectada"
      : "Todavía no hay una cuenta de Google conectada.";
    loginBtn.textContent = connected ? "Cambiar cuenta" : "Vincular cuenta";
    logoutBtn.disabled = !connected;
    pausedToggle.checked = status.paused;
  } catch (err) {
    console.error("GetAuthStatus failed", err);
  }
}

async function beginLogin(): Promise<void> {
  authHint.textContent = "Abriendo el navegador para autorizar Go2Drive…";
  loginBtn.disabled = true;
  try {
    await UI.BeginLogin();
  } catch (err) {
    console.error("BeginLogin failed", err);
    const detail = err instanceof Error ? err.message : String(err ?? "");
    authHint.textContent = detail.includes("credenciales OAuth")
      ? "Esta compilación no tiene credenciales de Google configuradas. Contactá a quien te pasó Go2Drive."
      : "No se pudo iniciar la vinculación. Revisá el log de la app.";
  } finally {
    loginBtn.disabled = false;
  }
}

async function logout(): Promise<void> {
  logoutBtn.disabled = true;
  try {
    await UI.Logout();
    await refreshAuth();
  } catch (err) {
    console.error("Logout failed", err);
    authHint.textContent = "No se pudo cerrar la sesión.";
  } finally {
    logoutBtn.disabled = false;
  }
}

async function togglePause(): Promise<void> {
  try {
    await UI.SetPaused(pausedToggle.checked);
  } catch (err) {
    console.error("SetPaused failed", err);
    pausedToggle.checked = !pausedToggle.checked;
  }
}

// ---------------------------------------------------------------------------
// Maintenance
// ---------------------------------------------------------------------------

async function runAction(action: () => Promise<void>): Promise<void> {
  try {
    await action();
  } catch (err) {
    console.error(err);
    setIndicator("La operación falló", true);
  }
}

async function clearHistory(): Promise<void> {
  const confirmed = window.confirm(
    "¿Borrar todo el historial local? Los archivos ya subidos en Drive no se eliminan.",
  );
  if (!confirmed) return;
  try {
    await UI.ClearHistory();
    setIndicator("Historial borrado", false);
  } catch (err) {
    console.error("ClearHistory failed", err);
    setIndicator("No se pudo limpiar el historial", true);
  }
}

// openDefaultApps opens the official Windows page because UserChoice is
// protected: Go2Drive can only advertise itself, the user confirms there.
async function openDefaultApps(): Promise<void> {
  defaultAppsHint.textContent =
    "Se abrirá Configuración de Windows. Buscá “Go2Drive”, elegilo y pulsá " +
    "“Establecer como predeterminado” para cada tipo de archivo que quieras abrir con la app.";
  await runAction(UI.OpenDefaultAppsSettings);
}

async function resetWindowsIntegration(): Promise<void> {
  const confirmed = window.confirm(
    "Se eliminarán el inicio automático, el menú contextual de las extensiones, " +
      "el acceso de “Enviar a”, el AUMID y el registro como programa predeterminado.\n\n" +
      "¿Restablecer la integración con Windows?",
  );
  if (!confirmed) return;

  const deleteData = window.confirm(
    "¿Querés eliminar también la carpeta de datos local %LOCALAPPDATA%\\Go2Drive?\n\n" +
      "Incluye la configuración, el historial y la sesión de Google.\n\n" +
      "«Aceptar» = borrar los datos y cerrar Go2Drive · «Cancelar» = conservar los datos",
  );

  // Stop pending autosaves so they cannot re-enable the integration flags.
  window.clearTimeout(saveTimer);
  resetIntegrationBtn.disabled = true;
  try {
    await saveChain.catch(() => undefined);
    await UI.ResetWindowsIntegration(deleteData);

    cfg.start_with_windows = false;
    cfg.context_menu_enabled = false;
    cfg.sendto_shortcut_enabled = false;
    startWithWindows.checked = false;
    contextMenu.checked = false;
    sendTo.checked = false;

    setIndicator(
      deleteData ? "Datos eliminados. Cerrando Go2Drive…" : "Integración con Windows eliminada",
      false,
      deleteData ? 0 : 2400,
    );
  } catch (err) {
    console.error("ResetWindowsIntegration failed", err);
    setIndicator("No se pudo restablecer la integración", true);
  } finally {
    resetIntegrationBtn.disabled = false;
  }
}

// ---------------------------------------------------------------------------
// Updates
// ---------------------------------------------------------------------------

async function refreshUpdateState(): Promise<void> {
  try {
    const state = (await UI.GetUpdateState()) as UpdateState | null;
    if (state) applyUpdateState(state);
  } catch (err) {
    console.error("GetUpdateState failed", err);
  }
}

function openUpdatesPanel(): void {
  activateTab("system");
  updateCard.scrollIntoView({ behavior: "smooth", block: "center" });
  updateCard.classList.add("update-card--highlight");
  window.setTimeout(() => updateCard.classList.remove("update-card--highlight"), 1600);
}

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 MB";
  const mb = bytes / (1024 * 1024);
  if (mb >= 10) return `${mb.toFixed(0)} MB`;
  return `${mb.toFixed(1)} MB`;
}

function describeUpdateError(error: UpdateErrorInfo): string {
  const detail = error.message || "Error desconocido";
  switch (error.stage) {
    case "check":
      return `No se pudo consultar el servidor de actualizaciones: ${detail}`;
    case "download":
      return `No se pudo descargar la actualización: ${detail}`;
    case "verify":
      return `La actualización descargada no pasó la verificación de integridad: ${detail}`;
    case "install":
      return `No se pudo preparar la actualización: ${detail}`;
    default:
      return detail;
  }
}

function applyUpdateState(state: UpdateState): void {
  updateState = state;
  const release = state.release ?? null;
  const relVersion = release?.version ? `v${release.version}` : "";

  let status = `Versión ${state.currentVersion}`;
  let description = "Comprobá si hay una versión nueva disponible.";

  switch (state.state) {
    case "unconfigured":
      description = "El sistema de actualizaciones no está disponible en esta compilación.";
      break;
    case "idle":
      break;
    case "checking":
      status = "Buscando actualizaciones…";
      description = "Consultando el canal estable.";
      break;
    case "up-to-date":
      status = `Versión ${state.currentVersion} al día`;
      description = state.skippedVersion
        ? `La versión v${state.skippedVersion} está omitida. Podés buscarla manualmente cuando quieras.`
        : "No hay versiones nuevas disponibles.";
      break;
    case "available":
      status = `Actualización disponible: ${relVersion}`;
      description = "Hay una versión nueva lista para descargar.";
      break;
    case "skipped":
      status = `Versión ${relVersion} omitida`;
      description = "No se avisará de esta versión. Usá «Buscar actualizaciones» para volver a ofrecerla.";
      break;
    case "downloading":
      status = `Descargando ${relVersion}…`;
      description = "La actualización se está descargando en segundo plano.";
      break;
    case "verifying":
      status = "Verificando la actualización…";
      description = "Comprobando la integridad del archivo descargado.";
      break;
    case "installing":
      status = "Preparando la actualización…";
      description = "Dejando la actualización lista para instalar.";
      break;
    case "ready":
      status = `${relVersion} lista para instalar`;
      description = state.queueBusy
        ? "Hay subidas en curso. Se te pedirá confirmación antes de reiniciar."
        : "Reiniciá Go2Drive para aplicar la actualización.";
      break;
    case "error":
      status = "No se pudo actualizar";
      description = state.error ? describeUpdateError(state.error) : "Ocurrió un error inesperado.";
      break;
  }

  updateStatus.textContent = status;
  updateDescription.textContent = description;

  const showRelease =
    !!release &&
    ["available", "skipped", "downloading", "verifying", "installing", "ready", "error"].includes(state.state);
  updateRelease.hidden = !showRelease;
  if (showRelease && release) {
    updateReleaseTitle.textContent = release.name || `Go2Drive ${relVersion}`;
    const meta: string[] = [relVersion];
    if (release.publishedAt) {
      const date = new Date(release.publishedAt);
      if (!Number.isNaN(date.getTime())) {
        meta.push(date.toLocaleDateString());
      }
    }
    if (release.size) {
      meta.push(formatBytes(release.size));
    }
    updateReleaseMeta.textContent = meta.filter(Boolean).join(" · ");
    updateNotes.textContent = release.notes?.trim() || "Sin notas de la versión.";
  }

  const showError = state.state === "error" && !!state.error?.message;
  updateError.hidden = !showError;
  updateError.textContent = showError && state.error ? describeUpdateError(state.error) : "";

  const inProgress = ["checking", "downloading", "verifying", "installing"].includes(state.state);
  const canSelf = state.canSelfUpdate;

  checkUpdateBtn.hidden = state.state === "unconfigured";
  checkUpdateBtn.disabled = inProgress || state.state === "ready";
  checkUpdateBtn.textContent = state.state === "skipped" ? "Buscar de nuevo" : "Buscar actualizaciones";

  downloadUpdateBtn.hidden = !(
    canSelf &&
    release &&
    (state.state === "available" || (state.state === "error" && state.error?.stage !== "check"))
  );
  downloadUpdateBtn.disabled = inProgress;
  downloadUpdateBtn.textContent = state.state === "error" ? "Reintentar descarga" : "Descargar";

  installUpdateBtn.hidden = !(canSelf && state.state === "ready");
  installUpdateBtn.disabled = inProgress;

  skipUpdateBtn.hidden = !(state.state === "available" && !!release);
  skipUpdateBtn.disabled = inProgress;

  manualDownloadBtn.hidden = canSelf;

  renderUpdateProgress(state);
}

function renderUpdateProgress(state: UpdateState): void {
  if (state.state === "downloading") {
    updateProgress.hidden = false;
    const progress = state.progress ?? null;
    const total = progress?.total ?? state.release?.size ?? 0;
    const written = progress?.written ?? 0;
    const pct = total > 0 ? Math.min(100, Math.round((written / total) * 100)) : 0;
    updateProgressBar.style.width = `${pct}%`;
    updateProgressText.textContent =
      total > 0
        ? `Descargando… ${pct}% (${formatBytes(written)} de ${formatBytes(total)})`
        : "Descargando…";
    return;
  }
  if (state.state === "verifying") {
    updateProgress.hidden = false;
    updateProgressBar.style.width = "100%";
    updateProgressText.textContent = "Verificando integridad…";
    return;
  }
  if (state.state === "installing") {
    updateProgress.hidden = false;
    updateProgressBar.style.width = "100%";
    updateProgressText.textContent = "Preparando la actualización…";
    return;
  }
  updateProgress.hidden = true;
  updateProgressBar.style.width = "0";
  updateProgressText.textContent = "";
}

function applyUpdateProgress(progress: UpdateProgress): void {
  if (!updateState) return;
  updateState = { ...updateState, progress };
  if (updateState.state === "downloading") {
    renderUpdateProgress(updateState);
  }
}

async function checkForUpdates(): Promise<void> {
  try {
    await UI.CheckForUpdates();
  } catch (err) {
    console.error("CheckForUpdates failed", err);
    await refreshUpdateState();
  }
}

async function downloadUpdate(): Promise<void> {
  try {
    await UI.DownloadUpdate();
  } catch (err) {
    console.error("DownloadUpdate failed", err);
    await refreshUpdateState();
  }
}

async function skipUpdate(): Promise<void> {
  const version = updateState?.release?.version;
  if (!version) return;
  try {
    await UI.SkipVersion(version);
  } catch (err) {
    console.error("SkipVersion failed", err);
    await refreshUpdateState();
  }
}

async function installUpdate(): Promise<void> {
  let force = false;
  if (updateState?.queueBusy) {
    const ok = window.confirm(
      "Hay subidas en curso. Si reiniciás ahora se cancelarán.\n\n¿Reiniciar y actualizar de todos modos?",
    );
    if (!ok) return;
    force = true;
  }
  installUpdateBtn.disabled = true;
  try {
    await UI.InstallUpdate(force);
  } catch (err) {
    const detail = err instanceof Error ? err.message : String(err ?? "");
    if (!force && detail.includes("uploads are still in progress")) {
      const ok = window.confirm(
        "Hay subidas en curso. Si reiniciás ahora se cancelarán.\n\n¿Reiniciar y actualizar de todos modos?",
      );
      if (ok) {
        try {
          await UI.InstallUpdate(true);
        } catch (retryErr) {
          console.error("InstallUpdate(force) failed", retryErr);
          await refreshUpdateState();
        }
      }
      return;
    }
    console.error("InstallUpdate failed", err);
    await refreshUpdateState();
  } finally {
    installUpdateBtn.disabled = false;
  }
}

async function openManualDownload(): Promise<void> {
  try {
    await UI.OpenManualDownload();
  } catch (err) {
    console.error("OpenManualDownload failed", err);
    setIndicator("No se pudo abrir la página de descargas", true);
  }
}

document.addEventListener("DOMContentLoaded", () => void init());
