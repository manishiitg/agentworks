#!/bin/bash

if type update-alternatives 2>/dev/null >&1; then
    # Remove previous link if it doesn't use update-alternatives
    if [ -L '/usr/bin/${executable}' -a -e '/usr/bin/${executable}' -a "`readlink '/usr/bin/${executable}'`" != '/etc/alternatives/${executable}' ]; then
        rm -f '/usr/bin/${executable}'
    fi
    update-alternatives --install '/usr/bin/${executable}' '${executable}' '/opt/${sanitizedProductName}/${executable}' 100 || ln -sf '/opt/${sanitizedProductName}/${executable}' '/usr/bin/${executable}'
else
    ln -sf '/opt/${sanitizedProductName}/${executable}' '/usr/bin/${executable}'
fi

# Check if user namespaces are supported by the kernel and working with a quick test:
if ! { [[ -L /proc/self/ns/user ]] && unshare --user true; }; then
    # Use SUID chrome-sandbox only on systems without user namespaces:
    chmod 4755 '/opt/${sanitizedProductName}/chrome-sandbox' || true
else
    chmod 0755 '/opt/${sanitizedProductName}/chrome-sandbox' || true
fi

# Install an AppArmor 4.0+ userns profile for the bundled Landlock launcher
# (and workspace-server, which starts it with private /tmp) so ShellWrap,
# private /tmp, hidden user-manager sockets, and read-only overlays work on
# Ubuntu 23.10+/24.04+ where kernel.apparmor_restrict_unprivileged_userns=1 (#6274).
# Only installed when AppArmor 4.0+ is present and parses the profile cleanly,
# so older distros (Ubuntu 22.04, Debian without AppArmor) are unaffected.
APPARMOR_PROFILE='/etc/apparmor.d/agentworks-landlock-runner'
if [ -d /sys/kernel/security/apparmor ] && [ -f /etc/apparmor.d/abi/4.0 ] && command -v apparmor_parser >/dev/null 2>&1; then
    TMP_PROFILE="$(mktemp /tmp/agentworks-apparmor.XXXXXX)"
    cat > "$TMP_PROFILE" <<'APPARMOR_EOF'
abi <abi/4.0>,

# AgentWorks Linux desktop sandbox (#6274): allow the bundled Landlock launcher
# and workspace-server to create unprivileged user+mount namespaces for
# ShellWrap, private /tmp, hidden user-manager sockets, and read-only overlays.
profile agentworks-landlock-runner /opt/${sanitizedProductName}/resources/bin/video-studio-landlock-runner flags=(unconfined) {
  userns,
}

profile agentworks-workspace-server /opt/${sanitizedProductName}/resources/workspace-server flags=(unconfined) {
  userns,
}
APPARMOR_EOF
    if apparmor_parser -Q "$TMP_PROFILE" >/dev/null 2>&1; then
        install -o root -g root -m 0644 "$TMP_PROFILE" "$APPARMOR_PROFILE"
        apparmor_parser -r "$APPARMOR_PROFILE" || true
    fi
    rm -f "$TMP_PROFILE"
fi

if hash update-mime-database 2>/dev/null; then
    update-mime-database /usr/share/mime || true
fi

if hash update-desktop-database 2>/dev/null; then
    update-desktop-database /usr/share/applications || true
fi
