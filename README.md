# AcheronGate CLI

`agate` переносит файлы между устройствами через API AcheronGate. Команды `put` и `get` загружают и скачивают файлы, а `agate ui` открывает интерактивный список.

## Быстрая установка

Установщик скачивает подходящий бинарник из последнего [публичного релиза](https://github.com/Skurik-SA/AcheronGateCLI/releases/latest). Для запуска `agate` достаточно установленного файла.

### macOS и Linux

```sh
curl -fsSL https://raw.githubusercontent.com/Skurik-SA/AcheronGateCLI/main/install.sh | sh
```

Установщик кладёт `agate` в `/usr/local/bin`. Если у тебя нет `sudo`, используй ту же команду с `sh -s -- --user` после `|`. Бинарник попадёт в `~/.local/bin`. Его можно сразу запустить через `~/.local/bin/agate --help`.

### Windows

Выполни в PowerShell:

```powershell
& ([ScriptBlock]::Create((Invoke-RestMethod 'https://raw.githubusercontent.com/Skurik-SA/AcheronGateCLI/main/install.ps1')))
```

Установщик кладёт `agate.exe` в `%LOCALAPPDATA%\Programs\Agate` и добавляет эту папку в пользовательский `PATH`. Проверь установку командой `agate --help`.

<details>
<summary>Ручная установка из GitHub Releases</summary>

Открой **Releases → Assets** и скачай файл для своего устройства. Для приватного репозитория зайди в GitHub с аккаунтом, у которого есть доступ.

| Устройство | Файл |
| --- | --- |
| macOS, Apple Silicon | `agate-darwin-arm64` |
| macOS, Intel | `agate-darwin-amd64` |
| Linux, x64 | `agate-linux-amd64` |
| Linux, ARM64 | `agate-linux-arm64` |
| Windows, x64 | `agate-windows-amd64.exe` |
| Windows, ARM64 | `agate-windows-arm64.exe` |

### macOS и Linux

Переименуй скачанный файл в `agate`. В терминале перейди в папку с ним и выполни:

```sh
sudo mkdir -p /usr/local/bin
sudo install -m 755 ./agate /usr/local/bin/agate
agate --help
```

Папка `/usr/local/bin` обычно уже входит в `PATH`, поэтому `agate` можно вызвать из любой папки. Для запуска из текущей папки без `sudo` выполни `chmod +x ./agate`, затем `./agate --help`.

### Windows

Переименуй скачанный файл в `agate.exe`. Открой PowerShell в папке с ним и выполни:

```powershell
$agateDir = "$env:LOCALAPPDATA\Programs\Agate"
New-Item -ItemType Directory -Force $agateDir | Out-Null
Copy-Item .\agate.exe "$agateDir\agate.exe"
$agateUserPath = [Environment]::GetEnvironmentVariable("Path", "User")
if ($agateDir -notin ($agateUserPath -split ";")) {
    [Environment]::SetEnvironmentVariable("Path", "$agateUserPath;$agateDir".Trim(";"), "User")
}
```

Открой новый PowerShell и проверь командой `agate --help`. Если используешь Windows Terminal, перезапусти окно целиком, чтобы оно подхватило новый `PATH`.

</details>

## Первый запуск

Для удалённого подключения укажи реальный HTTPS-адрес своего API через `agate setup`. В примере ниже замени `agate.example.com` на свой домен и `ТВОЙ_ЛОГИН` на логин AcheronGate.

```sh
agate setup https://agate.example.com
agate health
agate login ТВОЙ_ЛОГИН
agate ui
```

Если API работает на этом же устройстве по `http://127.0.0.1:8000`, начни с `agate health`. Это адрес по умолчанию. Скачанные файлы попадают в папку запуска. Чтобы сохранить другую папку, используй `agate dir ПУТЬ` или `g → 2` в UI.

На Linux без системного хранилища ключей доступен разовый вход через `agate ui --ask-password ТВОЙ_ЛОГИН`. При запуске UI одной командой по SSH выдели терминал с помощью `ssh -t`.

## Обновление

Закрой `agate ui` и повтори команду быстрой установки. При ручной установке скачай новый бинарник и замени установленный файл в той же папке. Адрес сервера, папка скачивания и сохранённая сессия хранятся отдельно.

## Удаление

Сначала закрой `agate ui` и выполни `agate logout`, чтобы отозвать сессию и удалить токен с устройства. При недоступном сервере `agate logout --local` удалит локальный токен. Если сохранял вход для нескольких серверов, повтори выход с `--server` для каждого адреса.

### macOS и Linux

Для обычной установки:

```sh
sudo rm -f /usr/local/bin/agate
```

Для установки с `--user` используй `rm -f ~/.local/bin/agate`. Если запускал файл из папки загрузок, удали его оттуда.

### Windows

В PowerShell удали бинарник и запись папки Agate из пользовательского `PATH`:

```powershell
$agateDir = "$env:LOCALAPPDATA\Programs\Agate"
$agateExe = Join-Path $agateDir 'agate.exe'
if (Test-Path -LiteralPath $agateExe) {
    Remove-Item -LiteralPath $agateExe -ErrorAction Stop
}
$agateUserPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if ($agateDir -in ($agateUserPath -split ';')) {
    $agateUserPath = ($agateUserPath -split ';' | Where-Object { $_ -ne $agateDir }) -join ';'
    [Environment]::SetEnvironmentVariable('Path', $agateUserPath, 'User')
}
```

Перезапусти терминал, чтобы он прочитал обновлённый `PATH`.

### Очистка настроек

Если хочешь удалить также сохранённый адрес и папку скачивания, удали каталог настроек `AcheronGateCLI`:

- macOS — `~/Library/Application Support/AcheronGateCLI`.
- Linux — `~/.config/AcheronGateCLI` или `$XDG_CONFIG_HOME/AcheronGateCLI`, если задан `XDG_CONFIG_HOME`.
- Windows — `%APPDATA%\AcheronGateCLI`.

## Сборка из исходников

Для сборки нужен Go версии из `go.mod` или новее. В корне проекта выполни:

```sh
go build -o agate .
```

При локальной сборке в Windows используй `go build -o agate.exe .`.

## Подготовка выпуска

Из корня проекта на macOS или Linux собери файлы для раздела **Assets**:

```sh
mkdir -p dist
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o dist/agate-darwin-arm64 .
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -trimpath -o dist/agate-darwin-amd64 .
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o dist/agate-linux-amd64 .
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o dist/agate-linux-arm64 .
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o dist/agate-windows-amd64.exe .
CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -trimpath -o dist/agate-windows-arm64.exe .
```

На GitHub открой **Releases → Draft a new release**, создай тег версии, например `v0.1.0`, и прикрепи шесть файлов из `dist`. Для быстрой установки опубликуй выпуск как обычный релиз. Установщики берут файлы из `releases/latest/download` по именам в таблице. [Инструкция GitHub по выпуску релизов](https://docs.github.com/en/repositories/releasing-projects-on-github/managing-releases-in-a-repository?tool=webui#creating-a-release)
