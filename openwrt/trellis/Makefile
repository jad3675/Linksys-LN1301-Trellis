# OpenWrt package for Trellis.
#
# Build inside an OpenWrt SDK with the packages feed installed (for
# golang-package.mk). The source is this repository: link this directory to
# <sdk>/package/trellis, or set TRELLIS_SRC.

include $(TOPDIR)/rules.mk

PKG_NAME:=trellis
PKG_VERSION:=0.11.2
PKG_RELEASE:=1

PKG_LICENSE:=MIT
PKG_LICENSE_FILES:=LICENSE
PKG_MAINTAINER:=Trellis contributors

PKG_BUILD_DEPENDS:=golang/host
PKG_BUILD_PARALLEL:=1
PKG_BUILD_FLAGS:=no-mips16

GO_PKG:=github.com/jad3675/Linksys-LN1301-Trellis
GO_PKG_BUILD_PKG:=$(GO_PKG)/cmd/trellis
# go:embed assets are not Go source, and vendor/modules.txt is what makes
# Go build from vendor/ offline; golang-build.sh only copies such files
# when asked.
GO_PKG_INSTALL_EXTRA:=internal/web/static/ vendor/modules.txt
GO_PKG_LDFLAGS_X:=main.version=$(PKG_VERSION)-r$(PKG_RELEASE)

# The package directory lives at <repo>/openwrt/trellis.
TRELLIS_SRC?=$(CURDIR)/../..

include $(INCLUDE_DIR)/package.mk
include $(TOPDIR)/feeds/packages/lang/golang/golang-package.mk

define Package/trellis
  SECTION:=net
  CATEGORY:=Network
  TITLE:=Trellis mesh Wi-Fi controller
  URL:=https://github.com/jad3675/Linksys-LN1301-Trellis
  DEPENDS:=$(GO_ARCH_DEPENDS)
  # Runtime-only dependencies, resolved from the release package feeds at
  # install or image-build time. As EXTRA_DEPENDS they land in the package
  # metadata without making the SDK rebuild the kernel, mac80211 and
  # hostapd just to compile a Go binary. The full wpad is required: the
  # basic one lacks 802.11s and mesh SAE. snmpd-ssl (not -nossl) is needed
  # for SNMPv3 with SHA-256 and AES.
  EXTRA_DEPENDS:=kmod-batman-adv (>=0), batctl-default (>=0), wpad-mbedtls (>=0), iw (>=0), snmpd-ssl (>=0)
endef

define Package/trellis/description
  Turns a set of OpenWrt access points into one managed mesh network:
  one primary node holds the configuration and serves the admin UI,
  member nodes are adopted with a button press and follow it.
  802.11s + batman-adv backhaul, 802.11r/k/v roaming, VLAN-aware SSIDs,
  per-node history, SNMP (TRELLIS-MIB) and traps.
endef

define Build/Prepare
	$(INSTALL_DIR) $(PKG_BUILD_DIR)
	tar -C $(TRELLIS_SRC) --exclude=.git --exclude=./openwrt --exclude=./build --exclude=./dist --exclude=./android -cf - . | tar -C $(PKG_BUILD_DIR) -xf -
endef

define Package/trellis/install
	$(call GoPackage/Package/Install/Bin,$(1))
	$(INSTALL_DIR) $(1)/etc/init.d $(1)/etc/uci-defaults $(1)/etc/rc.wps $(1)/lib/upgrade/keep.d
	$(INSTALL_DIR) $(1)/usr/libexec $(1)/usr/share/snmp/mibs
	$(INSTALL_DIR) $(1)/etc/hotplug.d/ntp
	$(INSTALL_DATA) ./files/trellis.ntp-hotplug $(1)/etc/hotplug.d/ntp/50-trellis
	$(INSTALL_BIN) ./files/trellis-snmp $(1)/usr/libexec/trellis-snmp
	$(INSTALL_BIN) ./files/trellis-slot $(1)/usr/libexec/trellis-slot
	$(INSTALL_DATA) $(PKG_BUILD_DIR)/mibs/TRELLIS-MIB.txt $(1)/usr/share/snmp/mibs/
	$(INSTALL_BIN) ./files/trellis.init $(1)/etc/init.d/trellis
	$(INSTALL_BIN) ./files/trellis.uci-defaults $(1)/etc/uci-defaults/90-trellis
	$(INSTALL_BIN) ./files/trellis.rc-wps $(1)/etc/rc.wps/10-trellis
	$(INSTALL_DATA) ./files/trellis.keep $(1)/lib/upgrade/keep.d/trellis
endef

$(eval $(call GoBinPackage,trellis))
$(eval $(call BuildPackage,trellis))
