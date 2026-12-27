# mailcat iOS Shortcuts

Setup notes for the two iOS Shortcuts described in [docs/SPEC.md](../docs/SPEC.md#9-ios-shortcuts).

You can either import (if only you had mailcat to do this...) the ready-made templates directly on your iPhone and fill in `Host` and `Token`:
- [mailcat_send_mail_template.shortcut](mailcat_send_mail_template.shortcut)
- [mailcat_get_mail_template.shortcut](mailcat_get_mail_template.shortcut)

…or build them manually using the steps below.

## Prerequisites

`Host`:
a. **Tailscale (recommended):**
  - run `tailscale serve --bg 8766`
  - your `Host` is `https://<host>.<tailnet>.ts.net` (make sure no trailing slash or space)
b. **LAN / Hotspot:**
  - add your machine's LAN IP to `listen` in `~/.config/mailcat/config.json`, e.g.:
  ```json
  "listen": ["127.0.0.1:8766", "192.168.1.20:8766"]
  ```
  - your `Host` is `http://<hostname>.local:8766` (no trailing slash).

`Token`:
- Grab your `Token` with `mailcat token`.

---

## Send to mailcat

### 1. Create the Shortcut
Open the **Shortcuts** app on your iPhone, tap **+**, and name it **Send to mailcat**.

### 2. Enable Share Sheet
1. Tap the **ⓘ** (Details) icon at the bottom.
2. Enable **Show in Share Sheet**.
3. Tap the **Receive ... from Share Sheet** header at the top of the editor and select:
   - **Images**
   - **Media**
   - **Files**
   - **PDFs**
   (Tap **Done**.)

### 3. Add Actions (in order)

1. **Text** → `https://<host>.<tailnet>.ts.net` (or `http://<hostname>.local:8766` in LAN mode — no trailing `/` or space)
2. **Set Variable** → Name `Host`, Input `Text`
3. **Text** → `<your mailcat token>`
4. **Set Variable** → Name `Token`, Input `Text`
5. **Count**
   - Count `Items` in `Shortcut Input`
6. **Repeat with Each** item in `Shortcut Input`
   - Inside the loop:
     1. **Get Contents of URL**
        - URL: `[Host]/upload` (tap the URL field, insert the `Host` variable, then type `/upload`)
        - Expand the arrow (**>**):
          - **Method**: `POST`
          - **Headers**: Add key `Authorization`, value `Bearer [Token]` (note the space after `Bearer`)
          - **Request Body**: `Form` (tap `JSON` to switch it to `Form`)
          - **Add new field** → choose **File**:
            - Key: `file`
            - Value: `Repeat Item`
     2. **If** `Contents of URL` (tap the variable pill and set **Type** to **Text**) **does not contain** `saved`
        - **Show Alert**
          - Title: `mailcat upload failed`
          - Message: `Contents of URL`
          - (Optional: uncheck *Show Cancel Button*)
        - **Stop This Shortcut**
     3. **End If**
7. **End Repeat**
8. **Show Notification**
   - Body: `Sent [Count] to mailcat`

---

## Get from mailcat

### 1. \[Optional\] Create the destination folder on your iPhone
Open the **Files** app and create a folder named **`mailcat`**

### 2. Create the Shortcut
Open the **Shortcuts** app, tap **+**, and name it **Get from mailcat**.
Add it where you like (e.g. to your Home Screen/Control Center).

### 3. Add Actions (in order)

1. **Text** → `https://<host>.<tailnet>.ts.net` (same `Host` as *Send to mailcat*, no trailing `/` or space)
2. **Set Variable** → Name `Host`, Input `Text`
3. **Text** → `<your mailcat token>`
4. **Set Variable** → Name `Token`, Input `Text`
5. **Get Contents of URL**
   - URL: `[Host]/outbox`
   - Expand (**>**):
     - **Method**: `GET`
     - **Headers**: Key `Authorization`, Value `Bearer [Token]`
6. **If** `Contents of URL` (tap pill → set **Type** to **Text**) **contains** `"error"`
   - **Show Alert**: `Contents of URL`
   - **Stop This Shortcut**
   - **End If**
7. **Get Dictionary from Input**
   - Input: `Contents of URL` (from step 5) — Shortcuts turns the JSON array into a list of Dictionaries.
   - *(Tip: store this in a variable `Items` with **Set Variable** so you can reference it cleanly in steps 8 and 10.)*
8. **Count**
   - Count `Items` in `Items`
9. **If** `Count` **is** `0`
   - **Show Notification**: `Nothing waiting`
   - **Stop This Shortcut**
   - **End If**
10. **Repeat with Each** item in `Items`
    - Inside the loop:
      1. **Get Dictionary Value**: Value for `id` in `Repeat Item` → **Set Variable** `ItemID`
      2. **Get Dictionary Value**: Value for `name` in `Repeat Item` → **Set Variable** `ItemName`
      3. **Get Contents of URL**
         - URL: `[Host]/outbox/[ItemID]`
         - Expand (**>**):
           - **Method**: `GET`
           - **Headers**: Key `Authorization`, Value `Bearer [Token]`
      4. **Match Text**
         - Pattern: `\.(jpe?g|png|heic|heif|gif|mov|mp4|avif)$`
         - Text: `[ItemName]`
         - Expand (**>**) → turn **Case Sensitive** **OFF**
      5. **If** `Matches` **has any value**
         - **Save to Photo Album**: `Contents of URL` to `Recents` *(pass `Contents of URL` directly — Photos ignores filenames, and `Set Name` can strip the image type)*
         - **Add to Variable**: `Saved Photo Media` → `ReceivedPhotos`
      6. **Otherwise**
         - **Set Name**: `Contents of URL` to `[ItemName]` (expand **>** → turn **Don't Include File Extension** **ON**)
         - **Save File**: `Renamed Item`
           - Expand (**>**):
             - **Ask Where to Save**: **OFF**
             - **Subpath / Folder**: select your `mailcat` folder
             - **Overwrite If File Exists**: **OFF**
      7. **End If**
      8. **Get Contents of URL** *(ack only after saving succeeds)*
         - URL: `[Host]/outbox/[ItemID]/ack`
         - Expand (**>**):
           - **Method**: `POST`
           - **Headers**: Key `Authorization`, Value `Bearer [Token]`
11. **End Repeat**
12. **Show Notification**
    - Body: `Got [Count] from mailcat`
13. *(Optional)* **If** `ReceivedPhotos` **has any value** → **Quick Look** `ReceivedPhotos` (or **Open App** `Photos`).

---

## Now test both directions!

**iPhone → Linux (*Send to mailcat*):**
- Open a photo, PDF, or video on your iPhone → **Share → Send to mailcat**.
- It lands in `~/Downloads/mailcat` and pops up a desktop notification with **Open** and **Show in folder**.

**Linux → iPhone (*Get from mailcat*):**
Queue a photo and a file on your Linux machine:
```sh
mailcat send photo.jpg document.pdf
```
Then run **Get from mailcat** on your iPhone:
- Media lands in **Photos**; PDFs and other files land in **Files/mailcat/**.
- Running it a second time shows `"Nothing waiting"`.
