#!/bin/bash
# =====================================================================
# FyClip RPM Package Build Script
# =====================================================================
# Builds the Go binary, stages the same file layout as the Debian
# package (debian/rules) plus AppStream metainfo, packs it as a
# payload tarball consumed by fyclip.spec, and runs rpmbuild.
# Output: dist/fyclip-<version>-1.<arch>.rpm

set -euo pipefail

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# Configuration
APP_NAME="FyClip"
BIN_NAME="fyclip"
APP_ID="com.sarwar.fyclip"
PKG_NAME="fyclip"
DIST_DIR="dist"
RPM_BUILD_DIR="${DIST_DIR}/rpm-build"
TOPDIR="${RPM_BUILD_DIR}/top"
STAGE="${RPM_BUILD_DIR}/stage"
VERSION=""

# Logging functions
log_info() { echo -e "${BLUE}[INFO]${NC} $1"; }
log_success() { echo -e "${GREEN}[SUCCESS]${NC} $1"; }
log_warn() { echo -e "${YELLOW}[WARN]${NC} $1"; }
log_error() { echo -e "${RED}[ERROR]${NC} $1"; }

# Get version from git or use default
get_version() {
    local tag
    tag=$(git describe --tags --abbrev=0 2>/dev/null || true)
    if [ -n "${tag}" ]; then
        printf '%s\n' "${tag#v}"
    else
        printf '%s\n' "2.10.1"
    fi
}

# Check if required tools are installed
check_dependencies() {
    log_info "Checking dependencies..."

    local missing=()

    if ! command -v go >/dev/null 2>&1; then
        missing+=("golang-go")
    fi

    if ! command -v rpmbuild >/dev/null 2>&1; then
        missing+=("rpm")
    fi

    command -v tar >/dev/null 2>&1 || missing+=("tar")

    if [ ${#missing[@]} -gt 0 ]; then
        log_error "Missing dependencies: ${missing[*]}"
        log_info "Install them with one of:"
        log_info "  sudo apt-get install ${missing[*]}        (Debian/Ubuntu)"
        log_info "  sudo dnf install rpm-build golang         (Fedora/RHEL)"
        exit 1
    fi

    log_success "All dependencies are installed"
}

# Clean previous builds
clean_build() {
    log_info "Cleaning previous builds..."
    rm -rf "${RPM_BUILD_DIR}"
    rm -f "${DIST_DIR}"/*.rpm
    log_success "Cleaned previous builds"
}

# Build the binary and stage the payload tree (mirrors debian/rules)
stage_payload() {
    log_info "Building binary and staging payload..."

    local build_time
    build_time=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
    # Baseline x86-64 (v1) like the other release builds: newer
    # toolchains default to -march=x86-64-v3, which glibc refuses
    # to start on pre-Haswell CPUs.
    CGO_ENABLED=1 GOAMD64="${GOAMD64:-v1}" go build -trimpath \
        -ldflags "-s -w -X main.Version=${VERSION} -X main.BuildTime=${build_time} -X github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/version.Version=${VERSION} -X github.com/Sarwarhridoy4/FyClip---Advanced-Clipboard-Manager/internal/version.BuildTime=${build_time}" \
        -o "${STAGE}/usr/bin/${BIN_NAME}" .
    chmod 0755 "${STAGE}/usr/bin/${BIN_NAME}"

    # Desktop file (installed under the AppStream id name, as in the .deb)
    install -Dm0644 debian/fyclip.desktop \
        "${STAGE}/usr/share/applications/${APP_ID}.desktop"

    # AppStream metainfo
    install -Dm0644 internal/app/assets/com.sarwar.fyclip.metainfo.xml \
        "${STAGE}/usr/share/metainfo/com.sarwar.fyclip.metainfo.xml"

    # Icons at all standard hicolor sizes, properly resized (same
    # fallback chain as debian/rules, plus ImageMagick).
    local size icon_dir
    for size in 16 24 32 48 64 128 256; do
        icon_dir="${STAGE}/usr/share/icons/hicolor/${size}x${size}/apps"
        mkdir -p "${icon_dir}"
        if python3 -c "import PIL" >/dev/null 2>&1; then
            python3 -c "from PIL import Image; img=Image.open('icon.png').convert('RGBA').resize((${size},${size}), getattr(Image, 'Resampling', Image).LANCZOS).save('${icon_dir}/com.sarwar.fyclip.png')"
        elif command -v convert >/dev/null 2>&1; then
            convert icon.png -resize "${size}x${size}" "${icon_dir}/com.sarwar.fyclip.png"
        else
            install -m0644 icon.png "${icon_dir}/com.sarwar.fyclip.png"
        fi
    done

    # Screenshots and icon remediation helper
    install -d "${STAGE}/usr/share/fyclip/screenshots"
    local screenshot
    for screenshot in internal/app/assets/screenshots/*.png; do
        [ -e "${screenshot}" ] || continue
        install -m0644 "${screenshot}" "${STAGE}/usr/share/fyclip/screenshots/"
    done
    install -Dm0755 fix-icons.sh "${STAGE}/usr/share/fyclip/fix-icons.sh"

    # Man page, license, and README
    install -Dm0644 debian/fyclip.1 "${STAGE}/usr/share/man/man1/fyclip.1"
    install -Dm0644 Licence "${STAGE}/usr/share/licenses/fyclip/Licence"
    install -Dm0644 README.md "${STAGE}/usr/share/doc/fyclip/README.md"

    log_success "Payload staged"
}

# Build the RPM from the staged payload via fyclip.spec
build_rpm_package() {
    log_info "Building RPM package..."

    mkdir -p "${TOPDIR}/SOURCES" "${TOPDIR}/SPECS" "${TOPDIR}/RPMS" "${TOPDIR}/BUILD"

    # Pack the staged tree for the spec to install into the buildroot
    tar -czf "${TOPDIR}/SOURCES/fyclip-${VERSION}-payload.tar.gz" -C "${STAGE}" .

    # Stamp the spec version from the release version
    sed -E "s/^Version:.*/Version:        ${VERSION}/" fyclip.spec > "${TOPDIR}/SPECS/fyclip.spec"

    local topdir_abs
    topdir_abs=$(cd "${TOPDIR}" && pwd)
    rpmbuild -bb --define "_topdir ${topdir_abs}" "${TOPDIR}/SPECS/fyclip.spec"

    # Collect the result(s) into dist/
    local built
    built=$(find "${TOPDIR}/RPMS" -name "${PKG_NAME}-${VERSION}-1.*.rpm" | head -n 1)
    if [ -z "${built}" ]; then
        log_error "RPM not found under ${TOPDIR}/RPMS"
        exit 1
    fi
    cp -f "${built}" "${DIST_DIR}/"
    log_success "RPM package built: ${DIST_DIR}/$(basename "${built}")"
}

# Verify the package
verify_package() {
    log_info "Verifying package..."

    local rpm_file
    rpm_file=$(find "${DIST_DIR}" -maxdepth 1 -name "${PKG_NAME}-${VERSION}-1.*.rpm" -print -quit)
    if [ -z "${rpm_file}" ]; then
        log_error "Package file not found"
        return 1
    fi

    log_info "Package: ${rpm_file}"
    rpm -qpi "${rpm_file}"
    log_info "Package contents:"
    rpm -qlp "${rpm_file}"
    log_success "Package verified"
}

# Main function
main() {
    echo -e "${BLUE}========================================${NC}"
    echo -e "${BLUE}  FyClip RPM Package Builder${NC}"
    echo -e "${BLUE}========================================${NC}"
    echo ""

    if [ -n "${1:-}" ]; then
        VERSION="${1#v}"
    else
        VERSION=$(get_version)
    fi

    log_info "Building ${APP_NAME} ${VERSION} RPM package"

    check_dependencies

    mkdir -p "${DIST_DIR}"
    clean_build
    mkdir -p "${STAGE}/usr/bin"

    stage_payload
    build_rpm_package
    verify_package

    echo ""
    echo -e "${GREEN}========================================${NC}"
    echo -e "${GREEN}  Build Complete!${NC}"
    echo -e "${GREEN}========================================${NC}"
    echo ""
    log_success "RPM package is available in ${DIST_DIR}/"
    echo ""
    log_info "To install the package:"
    log_info "  sudo dnf install ${DIST_DIR}/${PKG_NAME}-${VERSION}-1.*.rpm"
    echo ""
    log_info "To remove the package:"
    log_info "  sudo dnf remove ${PKG_NAME}"
}

# Run main function
main "$@"
