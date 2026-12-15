# Flashing the Linksys MX4300 (LN1301)

The MX4300 has two firmware slots (A/B). Installing writes OpenWrt to the
slot you aren't running from, so the old firmware stays in the other slot as
a fallback. The bootloader also switches slots by itself after three failed
boots in a row.

Use the **MX4300** image. The Linksys HomeWRK looks similar but needs its own
image; flashing the wrong one gives a non-booting slot.

Files (from `dist/` or a release):

- `...-linksys_mx4300-squashfs-factory.bin`: for installing from stock
  firmware or onto the other slot.
- `...-linksys_mx4300-squashfs-sysupgrade.bin`: for upgrading a node that
  already runs this image.

## From stock Linksys firmware

1. Connect a computer to a LAN port and open the Linksys web UI (default
   `https://192.168.1.1/`). Skip the app prompt.
2. Click **CA** in the bottom right corner to open the extra admin pages.
3. Find the manual firmware update option (the label depends on the stock
   firmware version), upload the `factory.bin` and start the update. Don't
   power off. The router reboots into OpenWrt with Trellis.
4. (Recommended) Put the image in the other slot too, so a bad boot can't
   fall back to stock. See "Writing the other slot" below.

## From OpenWrt or an earlier Trellis build

If it already runs a Trellis image, use `sysupgrade`. Trellis state
(`/etc/trellis`) is kept:

```
scp -O openwrt-...-squashfs-sysupgrade.bin root@<node>:/tmp/
ssh root@<node> sysupgrade -v /tmp/openwrt-...-squashfs-sysupgrade.bin
```

From plain OpenWrt, use the factory image on the other slot:

## Writing the other slot

```
scp -O openwrt-...-squashfs-factory.bin root@<node>:/tmp/fw.bin
ssh root@<node>
fw_printenv -n boot_part        # prints 1 or 2: the slot running now
# if it printed 1:
mtd -r -e alt_kernel -n write /tmp/fw.bin alt_kernel
# if it printed 2:
mtd -r -e kernel -n write /tmp/fw.bin kernel
```

`-r` reboots into the slot you just wrote.

## Going back to stock

Download the stock image (`FW_MX4300_*.img`) from Linksys support, copy it
over, check `fw_printenv -n boot_part`, and write it to the other slot the
same way as above. After a few failed boots the bootloader also falls back
on its own.

## After flashing

- The node gets its address by DHCP from your router. Its hostname is
  `trellis-` plus 8 hex characters.
- Recovery when things go wrong:
  - **Serial console:** 115200 8N1, 3.3 V.
  - **OpenWrt failsafe:** press the reset button repeatedly while the light
    flashes during boot. You get `192.168.1.1` with no network services.
    `firstboot && reboot` wipes everything, including Trellis state.

## Things to check on first boot

Trellis is not yet tested on MX4300 hardware, so check these on the first
unit:

- `trellis status` shows the backhaul on the 5 GHz radio that covers
  channels 100 to 165 (`trellis render | grep tr_mesh.device`). If it picked
  the wrong radio, set **Backhaul radio override** on that node.
- `iw dev tr-mesh info` shows channel 149 once a second node has joined, and
  `batctl n` lists the other node.
- Client SSIDs show up on 2.4 GHz and the lower 5 GHz radio.
- `logread -e trellis` has no repeated `apply:` errors.
