// Local Tally Agent (tally-connector-2): vet, test, build the Windows executable, archive it.
// Independent pipeline; the agent is distributed as a Windows program/service, never as a container.
def run(String cmd) { if (isUnix()) { sh cmd } else { bat cmd } }

pipeline {
    agent any
    options { timestamps(); disableConcurrentBuilds(); buildDiscarder(logRotator(numToKeepStr: '30')) }
    parameters {
        string(name: 'BRANCH', defaultValue: 'main', description: 'Branch to build')
        string(name: 'VERSION', defaultValue: '1.0.0', description: 'Agent version stamped into the executable')
    }
    environment { CGO_ENABLED = '0' }
    stages {
        stage('Checkout') {
            steps { checkout([$class: 'GitSCM', branches: [[name: "*/${params.BRANCH}"]], userRemoteConfigs: scm.userRemoteConfigs]) }
        }
        stage('Vet') { steps { run 'go vet ./...' } }
        stage('Test') { steps { run 'go test ./...' } }
        stage('Build (windows/amd64)') {
            steps {
                withEnv(['GOOS=windows', 'GOARCH=amd64']) {
                    run "go build -trimpath -ldflags \"-s -w -X main.version=${params.VERSION}\" -o dist/tally-agent.exe ./cmd/tally-agent"
                    run 'go build -trimpath -ldflags "-s -w" -o dist/fake-tally.exe ./cmd/fake-tally'
                }
                script {
                    if (isUnix()) { sh 'cd dist && sha256sum *.exe > SHA256SUMS.txt' }
                    else { powershell 'Get-FileHash dist\\*.exe -Algorithm SHA256 | % { "{0}  {1}" -f $_.Hash.ToLower(), (Split-Path $_.Path -Leaf) } | Set-Content dist\\SHA256SUMS.txt' }
                }
            }
        }
        // Code signing (recommended before distribution) would go here, using a signing certificate held in Jenkins.
    }
    post { success { archiveArtifacts artifacts: 'dist/*', fingerprint: true } }
}
