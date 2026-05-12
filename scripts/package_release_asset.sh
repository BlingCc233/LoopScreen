#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 3 ]; then
  echo "usage: $0 <platform> <artifact> <version>" >&2
  exit 64
fi

platform="$1"
artifact="$2"
version="$3"
app_name="VibeScreen"
dist_dir="dist"

mkdir -p "$dist_dir"

case "$platform" in
  darwin/arm64)
    app_dir="bin/${app_name}.app"
    if [ ! -d "$app_dir" ]; then
      echo "missing app bundle: $app_dir" >&2
      exit 1
    fi
    stage="$(mktemp -d)"
    trap 'rm -rf "$stage"' EXIT
    cp -R "$app_dir" "$stage/"
    dmg_path="${dist_dir}/${app_name}_${version}_${artifact}.dmg"
    if command -v create-dmg >/dev/null 2>&1; then
      create-dmg \
        --volname "${app_name} ${version}" \
        --window-pos 200 120 \
        --window-size 820 460 \
        --icon-size 100 \
        --icon "${app_name}.app" 220 230 \
        --hide-extension "${app_name}.app" \
        --app-drop-link 600 230 \
        "$dmg_path" \
        "$stage"
    else
      hdiutil create \
        -volname "${app_name} ${version}" \
        -srcfolder "$stage" \
        -ov \
        -format UDZO \
        "$dmg_path"
    fi
    ;;
  windows/amd64)
    exe_path="bin/${app_name}.exe"
    if [ ! -f "$exe_path" ]; then
      echo "missing Windows executable: $exe_path" >&2
      exit 1
    fi
    cp -f "$exe_path" "${dist_dir}/${app_name}_${version}_${artifact}.exe"
    ;;
  linux/amd64)
    binary_path="bin/${app_name}"
    if [ ! -f "$binary_path" ]; then
      echo "missing Linux binary: $binary_path" >&2
      exit 1
    fi
    stage="$(mktemp -d)"
    trap 'rm -rf "$stage"' EXIT
    install -m 0755 "$binary_path" "${stage}/${app_name}"
    install -m 0644 build/appicon.png "${stage}/${app_name}.png"
    if [ -f "build/linux/${app_name}.desktop" ]; then
      install -m 0644 "build/linux/${app_name}.desktop" "${stage}/${app_name}.desktop"
    elif [ -f "build/linux/desktop" ]; then
      install -m 0644 "build/linux/desktop" "${stage}/${app_name}.desktop"
    fi
    cat > "${stage}/install.sh" <<EOF
#!/usr/bin/env bash
set -euo pipefail
install -Dm755 "${app_name}" "\${HOME}/.local/bin/${app_name}"
install -Dm644 "${app_name}.png" "\${HOME}/.local/share/icons/hicolor/1024x1024/apps/${app_name}.png"
install -Dm644 "${app_name}.desktop" "\${HOME}/.local/share/applications/${app_name}.desktop"
update-desktop-database "\${HOME}/.local/share/applications" >/dev/null 2>&1 || true
echo "${app_name} installed to \${HOME}/.local/bin/${app_name}"
EOF
    chmod +x "${stage}/install.sh"
    tar -czf "${dist_dir}/${app_name}_${version}_${artifact}.tar.gz" -C "$stage" .
    ;;
  *)
    echo "unsupported platform: $platform" >&2
    exit 65
    ;;
esac
