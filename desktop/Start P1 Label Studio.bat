@echo off
cd /d "%~dp0"
python -c "import qrcode, PIL, bleak" 2>nul || (
  echo Installing required packages...
  python -m pip install -r requirements.txt
)
start "" pythonw label_studio.py
