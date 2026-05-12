import { Dialogs, Events, Window } from "@wailsio/runtime";
import { MediaService } from "../bindings/vcreen.local/vibescreen";
import type { main } from "../bindings/vcreen.local/vibescreen/models";

type MediaItem = main.MediaItem;
type FrameCallback = (now: number, metadata: unknown) => void;
type VideoWithFrameCallback = HTMLVideoElement & {
    requestVideoFrameCallback?: (callback: FrameCallback) => number;
};

const shell = document.getElementById("app") as HTMLDivElement;
const videoA = document.getElementById("video-a") as HTMLVideoElement;
const videoB = document.getElementById("video-b") as HTMLVideoElement;
const canvas = document.getElementById("video-canvas") as HTMLCanvasElement;
const canvasContext = canvas.getContext("2d", { alpha: false }) as CanvasRenderingContext2D;
const title = document.getElementById("track-title") as HTMLDivElement;
const detail = document.getElementById("track-detail") as HTMLDivElement;
const openLibrary = document.getElementById("open-library") as HTMLButtonElement;
const playToggle = document.getElementById("play-toggle") as HTMLButtonElement;
const previousButton = document.getElementById("prev-video") as HTMLButtonElement;
const nextButton = document.getElementById("next-video") as HTMLButtonElement;
const closeWindow = document.getElementById("close-window") as HTMLButtonElement;
const minimiseWindow = document.getElementById("minimise-window") as HTMLButtonElement;
const fullscreenWindow = document.getElementById("fullscreen-window") as HTMLButtonElement;

let playlist: MediaItem[] = [];
let currentIndex = -1;
let currentItem: MediaItem | null = null;
let activeVideo = videoA;
let standbyVideo = videoB;
let standbyReady = false;
let coverMode: "cover" | "contain" = "cover";
let hudTimer = 0;
let controlsTimer = 0;
let playbackToken = 0;
let loopWatchTimer = 0;
let loopSwitching = false;
let canvasGuardVisible = false;

const CONTROLS_IDLE_MS = 1500;
const STARTUP_FRAME_SKIP = 4;
const LOOP_GUARD_SECONDS = 0.16;

prepareVideo(videoA);
prepareVideo(videoB);
clearCanvas();
resizeCanvas();
window.addEventListener("resize", resizeCanvas);

function prepareVideo(element: HTMLVideoElement): void {
    element.muted = true;
    element.loop = false;
    element.playsInline = true;
    element.preload = "auto";
    element.disablePictureInPicture = true;
    element.controls = false;
    element.addEventListener("loadedmetadata", () => {
        if (element === activeVideo) {
            updateDetail();
        }
    });
    element.addEventListener("play", () => {
        if (element === activeVideo) {
            shell.classList.add("is-playing");
            scheduleLoopWatcher(playbackToken);
        }
    });
    element.addEventListener("pause", () => {
        if (element === activeVideo && !loopSwitching) {
            shell.classList.remove("is-playing");
            stopLoopWatcher();
        }
    });
    element.addEventListener("ended", () => {
        if (element === activeVideo) {
            void switchToStandbyLoop(playbackToken);
        }
    });
    element.addEventListener("error", () => {
        if (element === activeVideo) {
            showDetail(videoErrorMessage(element));
            showHUDFor();
        }
    });
}

function showControls(): void {
    shell.classList.add("controls-visible");
    window.clearTimeout(controlsTimer);
    controlsTimer = window.setTimeout(() => shell.classList.remove("controls-visible"), CONTROLS_IDLE_MS);
}

for (const eventName of ["mousemove", "mousedown", "keydown", "wheel", "touchstart"]) {
    document.addEventListener(eventName, showControls, { passive: true });
}

async function loadItem(item: MediaItem, index: number): Promise<void> {
    const token = ++playbackToken;
    activeVideo = videoA;
    standbyVideo = videoB;
    standbyReady = false;
    loopSwitching = false;
    currentItem = item;
    currentIndex = index;
    shell.style.setProperty("--custom-contextmenu-data", JSON.stringify(item.path));
    shell.classList.add("has-video");
    title.textContent = item.name;
    showDetail("Preparing loop");
    showHUDFor();

    stopLoopWatcher();
    clearVideo(videoA);
    clearVideo(videoB);
    clearCanvas();
    showCanvasGuard();

    try {
        await loadVideoSource(activeVideo, item.url, token);
    } catch {
        if (token !== playbackToken) {
            return;
        }
        const message = videoErrorMessage(activeVideo);
        clearVideo(activeVideo);
        showDetail(message);
        showHUDFor();
        return;
    }
    if (token !== playbackToken) {
        return;
    }

    showVideo(activeVideo);
    const started = await safePlay(activeVideo);
    if (token !== playbackToken) {
        return;
    }
    if (!started) {
        showDetail("Click play to start this video");
        showHUDFor();
        return;
    }

    await waitForFreshFrames(activeVideo, token, STARTUP_FRAME_SKIP, 1400);
    if (token !== playbackToken) {
        return;
    }

    hideCanvasGuard();
    scheduleLoopWatcher(token);
    updateDetail();
    showHUDFor();
    void primeStandby(token);
}

async function loadVideoSource(element: HTMLVideoElement, url: string, token: number): Promise<void> {
    clearVideo(element);
    element.src = url;
    element.currentTime = 0;
    element.load();
    await waitForReady(element);
    if (token !== playbackToken) {
        throw new Error("stale video load");
    }
}

function waitForReady(element: HTMLVideoElement): Promise<void> {
    if (element.readyState >= HTMLMediaElement.HAVE_CURRENT_DATA) {
        return Promise.resolve();
    }
    return new Promise((resolve, reject) => {
        const cleanup = () => {
            element.removeEventListener("loadeddata", onReady);
            element.removeEventListener("canplay", onReady);
            element.removeEventListener("error", onError);
        };
        const onReady = () => {
            cleanup();
            resolve();
        };
        const onError = () => {
            cleanup();
            reject(element.error ?? new Error("Video failed to load"));
        };
        element.addEventListener("loadeddata", onReady, { once: true });
        element.addEventListener("canplay", onReady, { once: true });
        element.addEventListener("error", onError, { once: true });
    });
}

function waitForFreshFrames(
    element: HTMLVideoElement,
    token: number,
    minimumFrames: number,
    timeoutMs: number,
): Promise<boolean> {
    return new Promise((resolve) => {
        let seen = 0;
        let settled = false;
        const timeout = window.setTimeout(() => done(false), timeoutMs);
        const done = (ok: boolean) => {
            if (settled) {
                return;
            }
            settled = true;
            window.clearTimeout(timeout);
            resolve(ok);
        };
        const step = () => {
            if (token !== playbackToken || !element.src) {
                done(false);
                return;
            }
            if (element.readyState >= HTMLMediaElement.HAVE_CURRENT_DATA) {
                seen++;
            }
            if (seen >= minimumFrames) {
                done(true);
                return;
            }
            requestNextVideoFrame(element, step);
        };
        requestNextVideoFrame(element, step);
    });
}

function requestNextVideoFrame(element: HTMLVideoElement, callback: () => void): void {
    const frameVideo = element as VideoWithFrameCallback;
    if (frameVideo.requestVideoFrameCallback) {
        frameVideo.requestVideoFrameCallback(() => callback());
    } else {
        window.requestAnimationFrame(() => callback());
    }
}

function resizeCanvas(): void {
    const width = Math.max(1, Math.round(canvas.clientWidth * window.devicePixelRatio));
    const height = Math.max(1, Math.round(canvas.clientHeight * window.devicePixelRatio));
    if (canvas.width !== width || canvas.height !== height) {
        canvas.width = width;
        canvas.height = height;
        if (canvasGuardVisible) {
            drawFrame(activeVideo);
        }
    }
}

function scheduleLoopWatcher(token: number): void {
    stopLoopWatcher();
    if (token !== playbackToken || loopSwitching || activeVideo.paused || !activeVideo.src) {
        return;
    }

    const duration = activeVideo.duration;
    if (!Number.isFinite(duration) || duration <= 0) {
        loopWatchTimer = window.setTimeout(() => scheduleLoopWatcher(token), 500);
        return;
    }

    const remaining = duration - activeVideo.currentTime;
    if (remaining <= LOOP_GUARD_SECONDS || activeVideo.ended) {
        void switchToStandbyLoop(token);
        return;
    }

    const delay = Math.min(Math.max((remaining - LOOP_GUARD_SECONDS) * 1000, 50), 1000);
    loopWatchTimer = window.setTimeout(() => scheduleLoopWatcher(token), delay);
}

function stopLoopWatcher(): void {
    window.clearTimeout(loopWatchTimer);
    loopWatchTimer = 0;
}

async function switchToStandbyLoop(token: number): Promise<void> {
    if (loopSwitching || token !== playbackToken || !currentItem) {
        return;
    }

    loopSwitching = true;
    stopLoopWatcher();

    const outgoing = activeVideo;
    const incoming = standbyVideo;
    const canUsePreparedStandby = isStandbyDrawable(incoming, currentItem.url);

    drawFrame(outgoing);
    showCanvasGuard();

    if (!canUsePreparedStandby) {
        try {
            await loadVideoSource(incoming, currentItem.url, token);
        } catch {
            if (token === playbackToken) {
                loopSwitching = false;
                showDetail(videoErrorMessage(incoming));
                showHUDFor();
            }
            return;
        }
    }
    if (token !== playbackToken) {
        return;
    }

    activeVideo = incoming;
    standbyVideo = outgoing;
    standbyReady = false;

    hideVideo(outgoing);
    showVideo(activeVideo);
    outgoing.pause();

    const started = await safePlay(activeVideo);
    if (token !== playbackToken) {
        return;
    }
    if (!started) {
        loopSwitching = false;
        showDetail("Click play to continue this video");
        showHUDFor();
        return;
    }

    await waitForFreshFrames(activeVideo, token, STARTUP_FRAME_SKIP, 1200);
    if (token !== playbackToken) {
        return;
    }

    hideCanvasGuard();
    loopSwitching = false;
    scheduleLoopWatcher(token);
    void primeStandby(token);
}

function isStandbyDrawable(element: HTMLVideoElement, url: string): boolean {
    return (
        standbyReady &&
        element.src === url &&
        element.readyState >= HTMLMediaElement.HAVE_CURRENT_DATA &&
        element.videoWidth > 0 &&
        element.videoHeight > 0
    );
}

async function primeStandby(token: number): Promise<void> {
    const item = currentItem;
    const element = standbyVideo;
    if (!item || token !== playbackToken) {
        return;
    }

    standbyReady = false;
    try {
        await loadVideoSource(element, item.url, token);
        if (token !== playbackToken || element !== standbyVideo) {
            return;
        }

        const started = await safePlay(element);
        if (started) {
            await waitForFreshFrames(element, token, STARTUP_FRAME_SKIP, 1200);
            element.pause();
            await seekToStart(element, token);
        }

        if (token === playbackToken && element === standbyVideo && element.src === item.url) {
            standbyReady = element.readyState >= HTMLMediaElement.HAVE_CURRENT_DATA;
        }
    } catch {
        if (token === playbackToken && element === standbyVideo) {
            standbyReady = false;
        }
    }
}

function seekToStart(element: HTMLVideoElement, token: number): Promise<boolean> {
    if (!element.src || element.readyState < HTMLMediaElement.HAVE_METADATA) {
        return Promise.resolve(false);
    }

    return new Promise((resolve) => {
        let settled = false;
        const timeout = window.setTimeout(() => done(false), 800);
        const done = (ok: boolean) => {
            if (settled) {
                return;
            }
            settled = true;
            window.clearTimeout(timeout);
            element.removeEventListener("seeked", onSeeked);
            resolve(ok);
        };
        const onSeeked = () => done(token === playbackToken);

        element.addEventListener("seeked", onSeeked, { once: true });
        try {
            element.currentTime = 0;
        } catch {
            done(false);
            return;
        }
        if (element.currentTime < 0.04) {
            window.requestAnimationFrame(() => done(token === playbackToken));
        }
    });
}

function drawFrame(element = activeVideo): void {
    if (!canvasContext || canvas.width === 0 || canvas.height === 0) {
        return;
    }
    if (!element.videoWidth || !element.videoHeight || element.readyState < HTMLMediaElement.HAVE_CURRENT_DATA) {
        clearCanvas();
        return;
    }

    const rect = fitRect(element.videoWidth, element.videoHeight, canvas.width, canvas.height, coverMode === "cover");
    canvasContext.fillStyle = "#020406";
    canvasContext.fillRect(0, 0, canvas.width, canvas.height);
    canvasContext.drawImage(element, rect.x, rect.y, rect.width, rect.height);
}

function clearCanvas(): void {
    if (!canvasContext) {
        return;
    }
    canvasContext.fillStyle = "#020406";
    canvasContext.fillRect(0, 0, canvas.width || 1, canvas.height || 1);
}

function fitRect(sourceWidth: number, sourceHeight: number, targetWidth: number, targetHeight: number, cover: boolean) {
    const scale = cover
        ? Math.max(targetWidth / sourceWidth, targetHeight / sourceHeight)
        : Math.min(targetWidth / sourceWidth, targetHeight / sourceHeight);
    const width = sourceWidth * scale;
    const height = sourceHeight * scale;
    return {
        x: (targetWidth - width) / 2,
        y: (targetHeight - height) / 2,
        width,
        height,
    };
}

function showHUDFor(duration = CONTROLS_IDLE_MS): void {
    shell.classList.add("show-hud");
    window.clearTimeout(hudTimer);
    hudTimer = window.setTimeout(() => shell.classList.remove("show-hud"), duration);
}

function showCanvasGuard(): void {
    canvasGuardVisible = true;
    shell.classList.add("canvas-guard");
}

function hideCanvasGuard(): void {
    canvasGuardVisible = false;
    shell.classList.remove("canvas-guard");
}

function showVideo(element: HTMLVideoElement): void {
    element.classList.add("is-active");
}

function hideVideo(element: HTMLVideoElement): void {
    element.classList.remove("is-active");
}

function clearVideo(element: HTMLVideoElement): void {
    hideVideo(element);
    element.pause();
    element.removeAttribute("src");
    element.load();
}

async function safePlay(element: HTMLVideoElement): Promise<boolean> {
    try {
        await element.play();
        return true;
    } catch {
        if (element === activeVideo) {
            shell.classList.remove("is-playing");
        }
        return false;
    }
}

function videoErrorMessage(element: HTMLVideoElement): string {
    const code = element.error?.code;
    if (code === 2) {
        return "Video could not be read from the local media server.";
    }
    if (code === 3) {
        return "The system decoder could not play this video.";
    }
    if (code === 4) {
        return "This video format is not supported by the system WebView.";
    }
    return "Video failed to load.";
}

function updateDetail(): void {
    if (!currentItem) {
        showDetail("Silent ambient loop");
        return;
    }
    const duration = Number.isFinite(activeVideo.duration) ? formatTime(activeVideo.duration) : "loading";
    const size = formatBytes(currentItem.size);
    showDetail(`${currentItem.extension.toUpperCase()} · ${duration} · ${size} · muted`);
}

function showDetail(text: string): void {
    detail.textContent = text;
}

function formatTime(seconds: number): string {
    const rounded = Math.max(0, Math.round(seconds));
    const minutes = Math.floor(rounded / 60);
    const rest = String(rounded % 60).padStart(2, "0");
    return `${minutes}:${rest}`;
}

function formatBytes(bytes: number): string {
    if (!bytes) {
        return "0 B";
    }
    const units = ["B", "KB", "MB", "GB"];
    let size = bytes;
    let unit = 0;
    while (size >= 1024 && unit < units.length - 1) {
        size /= 1024;
        unit++;
    }
    return `${size.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`;
}

async function openFiles(): Promise<void> {
    const selection = await Dialogs.OpenFile({
        Title: "Choose ambient videos",
        ButtonText: "Play",
        AllowsMultipleSelection: true,
        CanChooseFiles: true,
        CanChooseDirectories: true,
        AllowsOtherFileTypes: true,
        Filters: [
            {
                DisplayName: "Video Files",
                Pattern: "*.mp4;*.mov;*.m4v;*.webm;*.mkv;*.avi;*.wmv;*.flv;*.mpeg;*.mpg;*.ts;*.m2ts;*.mts;*.ogv;*.3gp",
            },
        ],
    });
    const paths = Array.isArray(selection) ? selection : selection ? [selection] : [];
    if (paths.length > 0) {
        await MediaService.OpenPaths(paths);
    }
}

function selectOffset(offset: number): void {
    if (playlist.length === 0) {
        return;
    }
    const next = (currentIndex + offset + playlist.length) % playlist.length;
    void MediaService.SetCurrent(playlist[next].path);
}

function togglePlay(): void {
    if (!activeVideo.src) {
        if (currentItem) {
            void loadItem(currentItem, currentIndex);
            return;
        }
        showDetail("Drop a video here or choose one");
        showHUDFor();
        return;
    }
    if (activeVideo.paused) {
        void safePlay(activeVideo).then(async (started) => {
            if (started) {
                if (!activeVideo.classList.contains("is-active")) {
                    showCanvasGuard();
                    showVideo(activeVideo);
                }
                if (canvasGuardVisible) {
                    await waitForFreshFrames(activeVideo, playbackToken, STARTUP_FRAME_SKIP, 1200);
                    hideCanvasGuard();
                }
                scheduleLoopWatcher(playbackToken);
            }
        });
    } else {
        activeVideo.pause();
        stopLoopWatcher();
    }
}

function setFit(mode: "cover" | "contain"): void {
    coverMode = mode;
    shell.classList.toggle("fit-contain", coverMode === "contain");
    if (canvasGuardVisible) {
        drawFrame(activeVideo);
    }
}

openLibrary.addEventListener("click", () => void openFiles());
playToggle.addEventListener("click", togglePlay);
previousButton.addEventListener("click", () => selectOffset(-1));
nextButton.addEventListener("click", () => selectOffset(1));
closeWindow.addEventListener("click", () => void Window.Close());
minimiseWindow.addEventListener("click", () => void Window.Minimise());
fullscreenWindow.addEventListener("click", () => void Window.ToggleFullscreen());

document.addEventListener("dblclick", (event) => {
    if ((event.target as HTMLElement).closest("button")) {
        return;
    }
    void Window.ToggleFullscreen();
});

document.addEventListener("keydown", (event) => {
    if (event.code === "Space") {
        event.preventDefault();
        togglePlay();
    } else if (event.key === "ArrowRight") {
        selectOffset(1);
    } else if (event.key === "ArrowLeft") {
        selectOffset(-1);
    } else if (event.key.toLowerCase() === "o") {
        void openFiles();
    } else if (event.key.toLowerCase() === "f") {
        void Window.ToggleFullscreen();
    }
});

Events.On("playlist-changed", (event) => {
    playlist = event.data as MediaItem[];
});

Events.On("media-selected", (event) => {
    const item = event.data as MediaItem;
    const index = playlist.findIndex((entry) => entry.path === item.path);
    void loadItem(item, index >= 0 ? index : 0);
});

Events.On("player-command", (event) => {
    const command = String(event.data ?? "");
    if (command === "toggle-pause") {
        togglePlay();
    } else if (command === "toggle-mute") {
        videoA.muted = !videoA.muted;
        videoB.muted = videoA.muted;
    } else if (command === "open-files") {
        void openFiles();
    } else if (command === "fit-cover") {
        setFit("cover");
    } else if (command === "fit-contain") {
        setFit("contain");
    } else if (command === "next") {
        selectOffset(1);
    } else if (command === "previous") {
        selectOffset(-1);
    } else if (command.startsWith("drop-error:")) {
        showDetail(command.replace("drop-error:", ""));
        showHUDFor();
    }
});

void MediaService.State().then((state) => {
    playlist = state.playlist ?? [];
    if (state.current) {
        const index = playlist.findIndex((entry) => entry.path === state.current?.path);
        void loadItem(state.current, index);
    } else {
        title.textContent = "No video loaded";
        showDetail("Drop a video here or choose one");
    }
});
