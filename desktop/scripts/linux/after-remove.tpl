#!/bin/bash

# Delete the link to the binary
if type update-alternatives >/dev/null 2>&1; then
    update-alternatives --remove '${executable}' '/usr/bin/${executable}'
else
    rm -f '/usr/bin/${executable}'
fi

# Unload and remove the AppArmor userns profile on package removal/purge
# (skip on upgrade so the replacement package's postinst reloads it cleanly).
case "$1" in
    remove|purge|'')
        APPARMOR_PROFILE='/etc/apparmor.d/agentworks-landlock-runner'
        if [ -f "$APPARMOR_PROFILE" ]; then
            if [ -d /sys/kernel/security/apparmor ] && command -v apparmor_parser >/dev/null 2>&1; then
                apparmor_parser -R "$APPARMOR_PROFILE" >/dev/null 2>&1 || true
            fi
            rm -f "$APPARMOR_PROFILE"
        fi
        ;;
esac
