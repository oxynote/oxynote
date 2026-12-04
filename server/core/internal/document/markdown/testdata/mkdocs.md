# Deploying

!!! note "Before you start"
    You need access to the **production** cluster.

??? warning "Rollbacks"
    A rollback restores the previous image only.

???+ info
    Logs stay for 30 days.

=== "Helm"

    ```sh
    helm upgrade app ./chart
    ```

=== "kubectl"

    ```sh
    kubectl apply -f app.yaml
    ```

Indented code without a fence:

    make deploy

*[HTML]: Hyper Text Markup Language
