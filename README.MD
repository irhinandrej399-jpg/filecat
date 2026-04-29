# Скопировать в буфер обмена
./filecat -dir ./src -ext .go,.md -copy

# Записать в файл
./filecat -dir ./src -ext .go -out result.txt

# Оба сразу
./filecat -dir ./src -copy -out result.txt